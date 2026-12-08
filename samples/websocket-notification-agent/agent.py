#!/usr/bin/env python3
# Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
#
# Choreo Labs licenses this file to you under the Apache License,
# Version 2.0 (the "License"); you may not use this file except
# in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

# Agent matching the "Build an AI agent that reacts to WebSocket
# notifications" guide. Connects to a WebSocket API proxy in WSO2 API
# Platform Cloud, and an MCP proxy and an LLM provider in AI Workspace,
# using your own deployed resources' URLs and credentials.
import asyncio
import json
import math
import os
import ssl
import sys
from urllib.parse import urlparse

import httpx2
import websockets
from google import genai
from google.genai import types as genai_types
from mcp import ClientSession
from mcp.client.streamable_http import streamable_http_client

REQUIRED_ENV_VARS = ["STOCK_WS_URL", "WS_ACCESS_TOKEN", "MCP_URL", "LLM_URL", "LLM_API_KEY"]

missing = [name for name in REQUIRED_ENV_VARS if not os.environ.get(name)]
if missing:
    print(f"[agent] Missing required environment variable(s): {', '.join(missing)}", file=sys.stderr)
    print("[agent] See README.md for where to get each one.", file=sys.stderr)
    sys.exit(1)

STOCK_WS_URL = os.environ["STOCK_WS_URL"]
WS_ACCESS_TOKEN = os.environ["WS_ACCESS_TOKEN"]
MCP_URL = os.environ["MCP_URL"]
LLM_URL = os.environ["LLM_URL"]
LLM_API_KEY = os.environ["LLM_API_KEY"]
MODEL = os.environ.get("MODEL", "gemini-3.6-flash")
try:
    THRESHOLD = float(os.environ.get("THRESHOLD", "1.5"))
    if not math.isfinite(THRESHOLD) or THRESHOLD < 0:
        raise ValueError
except ValueError:
    print("[agent] THRESHOLD must be a finite, non-negative number.", file=sys.stderr)
    sys.exit(1)

if urlparse(STOCK_WS_URL).scheme != "wss":
    print("[agent] STOCK_WS_URL must use wss://, so the access token is encrypted in transit.", file=sys.stderr)
    sys.exit(1)

if urlparse(LLM_URL).scheme != "https":
    print("[agent] LLM_URL must use https://, so the API key is encrypted in transit.", file=sys.stderr)
    sys.exit(1)

if urlparse(MCP_URL).scheme != "https":
    print("[agent] MCP_URL must use https://, so tool calls and results are encrypted in transit.", file=sys.stderr)
    sys.exit(1)

# The gateway's TLS certificate is always verified, so the API key only goes to
# the real gateway. If it uses a self-signed or private-CA certificate (the
# self-hosted AI gateway from the guide's Step 3 does by default), point
# LLM_CA_CERT at a PEM file holding that certificate or its CA.
LLM_CA_CERT = os.environ.get("LLM_CA_CERT")
if LLM_CA_CERT:
    try:
        TLS_VERIFY = ssl.create_default_context(cafile=LLM_CA_CERT)
    except (OSError, ssl.SSLError) as err:
        print(f"[agent] Could not load LLM_CA_CERT ({LLM_CA_CERT}): {err}", file=sys.stderr)
        sys.exit(1)
else:
    TLS_VERIFY = True


async def handle_notification(notification, tools_session, gemini_tools, gemini):
    symbol = notification["symbol"]
    price = notification["price"]
    change_percent = notification["change_percent"]

    if abs(change_percent) <= THRESHOLD:
        print(f"[agent] {symbol} {change_percent}% -- below threshold, skipping")
        return

    print(f"[agent] {symbol} {change_percent}% at ${price} -- threshold crossed, asking Gemini...")

    try:
        response = await gemini.aio.models.generate_content(
            model=MODEL,
            contents=(
                f"A stock notification just fired.\nSymbol: {symbol}\n"
                f"Price: ${price}\nChange: {change_percent}%\n\n"
                "Decide which single tool to call to handle it."
            ),
            config=genai_types.GenerateContentConfig(
                tools=[genai_types.Tool(function_declarations=gemini_tools)]
            ),
        )
    except Exception as err:
        # A busy or slow model shouldn't end the run. Skip this tick and
        # carry on with the next one.
        print(f"[agent] LLM call failed, skipping this tick: {type(err).__name__}")
        return

    candidate = response.candidates[0] if response.candidates else None
    if candidate is None or candidate.content is None or not candidate.content.parts:
        print("[agent] Gemini returned no tool candidate, skipping this tick.")
        return

    for part in candidate.content.parts:
        if not part.function_call:
            continue
        name = part.function_call.name
        args = dict(part.function_call.args)
        print(f'[agent] Gemini chose "{name}" with arguments {args}')
        result = await tools_session.call_tool(name, arguments=args)
        text = result.content[0].text if result.content else ""
        print(f"[agent] tool result: {text}")
        return

    print("[agent] Gemini did not choose a tool.")


async def run_agent():
    http_options = genai_types.HttpOptions(
        base_url=LLM_URL,
        headers={"X-API-Key": LLM_API_KEY},
        client_args={"verify": TLS_VERIFY},
    )
    gemini = genai.Client(api_key="placeholder", http_options=http_options)

    # The MCP proxy is on the same gateway, so it trusts the same certificate.
    # This client takes it directly; the timeouts match the MCP transport's own.
    mcp_http_client = httpx2.AsyncClient(timeout=httpx2.Timeout(30, read=300), verify=TLS_VERIFY)

    async with mcp_http_client, streamable_http_client(MCP_URL, http_client=mcp_http_client) as (read, write):
        async with ClientSession(read, write) as tools_session:
            await tools_session.initialize()
            tools = await tools_session.list_tools()
            gemini_tools = [
                genai_types.FunctionDeclaration(
                    name=t.name, description=t.description, parameters=t.input_schema
                )
                for t in tools.tools
            ]

            ws_headers = {"Authorization": f"Bearer {WS_ACCESS_TOKEN}"}
            async with websockets.connect(STOCK_WS_URL, additional_headers=ws_headers) as ws:
                print(f"[agent] connected to {STOCK_WS_URL}")
                async for message in ws:
                    try:
                        notification = json.loads(message)
                        notification["symbol"] = str(notification["symbol"])
                        notification["price"] = float(notification["price"])
                        notification["change_percent"] = float(notification["change_percent"])
                    except (json.JSONDecodeError, TypeError, KeyError, ValueError) as err:
                        # One malformed message shouldn't end the run: log it and
                        # keep consuming. The contents are not printed, since a
                        # notification can carry data not meant for the log.
                        print(f"[agent] skipping malformed notification: {type(err).__name__}")
                        continue
                    await handle_notification(notification, tools_session, gemini_tools, gemini)


if __name__ == "__main__":
    asyncio.run(run_agent())
