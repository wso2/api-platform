# Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""The caller API: the worked-out values, the layer rule and the enums. Mirrors the Go tests."""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

SRC = Path(__file__).resolve().parents[1] / "src"
if str(SRC) not in sys.path:
    sys.path.insert(0, str(SRC))

from apip_sdk_core import (  # noqa: E402
    ActorInfo,
    AuthContext,
    CallerContext,
    CallerType,
    Delegation,
    caller_layer,
    resolve_caller,
)


def agent(id_: str, **kw) -> ActorInfo:
    return ActorInfo(subject=id_, type=CallerType.AGENT, **kw)


class CallerPropertiesTest(unittest.TestCase):
    def test_worked_out_values(self):
        cases = [
            # name, caller, acting_type, agent, user, external_actor
            ("default: unknown", CallerContext(), CallerType.UNKNOWN, "", "", False),
            ("Alice herself", CallerContext(subject="alice", subject_type=CallerType.USER), CallerType.USER, "", "alice", False),
            ("agent books for Alice", CallerContext(subject="alice", subject_type=CallerType.USER, actor=agent("agent-travel-42")), CallerType.AGENT, "agent-travel-42", "alice", False),
            ("agent with its own token", CallerContext(subject="agent-travel-42", subject_type=CallerType.AGENT), CallerType.AGENT, "agent-travel-42", "", False),
            ("billing service", CallerContext(subject="billing-svc", subject_type=CallerType.APPLICATION), CallerType.APPLICATION, "", "", False),
            ("untyped actor", CallerContext(subject="alice", subject_type=CallerType.USER, actor=ActorInfo(subject="mystery-bot")), CallerType.UNKNOWN, "", "alice", False),
            ("another IdP's agent", CallerContext(subject="alice", subject_type=CallerType.USER, actor=agent("booking-bot", external=True)), CallerType.AGENT, "booking-bot", "alice", True),
            ("a user acts for an agent subject", CallerContext(subject="agent-travel-42", subject_type=CallerType.AGENT, actor=ActorInfo(subject="bob", type=CallerType.USER)), CallerType.USER, "agent-travel-42", "", False),
        ]
        for name, c, acting, agent_id, user, external in cases:
            with self.subTest(name):
                self.assertEqual(acting, c.acting_type)
                self.assertEqual(agent_id, c.agent)
                self.assertEqual(user, c.user)
                self.assertEqual(external, c.external_actor)

    def test_plain_strings_still_work(self):
        c = CallerContext(subject="ag", subject_type="agent")  # type: ignore[arg-type]
        self.assertEqual("agent", c.acting_type)
        self.assertIs(CallerType.AGENT, c.acting_type)
        self.assertEqual("ag", c.agent)
        # An empty or unknown value reads as unknown, never as free text.
        self.assertIs(CallerType.UNKNOWN, CallerContext(subject_type="").acting_type)  # type: ignore[arg-type]
        self.assertIs(CallerType.UNKNOWN, CallerType("robot"))
        self.assertEqual("agent", str(CallerType.AGENT))

    def test_delegation(self):
        self.assertIs(Delegation.DIRECT, CallerContext().delegation)
        self.assertIs(Delegation.DELEGATED, CallerContext(delegated=True, actor=agent("a")).delegation)
        self.assertIs(Delegation.SYNTHESISED, CallerContext(delegated=True, actor=agent("a", synthesised=True)).delegation)
        self.assertIs(Delegation.MALFORMED, CallerContext(delegated=True, actor=ActorInfo(malformed=True)).delegation)
        # A cut chain is still delegated; chain_truncated says it was cut.
        self.assertIs(Delegation.DELEGATED, CallerContext(delegated=True, chain_truncated=True, actor=agent("a")).delegation)
        # A malformed act wins over a synthesised actor.
        self.assertIs(Delegation.MALFORMED, CallerContext(delegated=True, actor=ActorInfo(malformed=True, synthesised=True)).delegation)


class CallerLayerTest(unittest.TestCase):
    def setUp(self):
        self.caller = CallerContext(subject="alice", subject_type=CallerType.USER, actor=agent("ag"))
        self.jwt = AuthContext(authenticated=True, subject="alice", auth_type="jwt", caller=self.caller)

    def test_later_layers_without_a_caller_do_not_hide_it(self):
        for name, head in [
            ("jwt-auth only", self.jwt),
            ("then a failed check", AuthContext(authenticated=False, previous=self.jwt)),
            ("then api-key-auth", AuthContext(authenticated=True, auth_type="apikey", previous=self.jwt)),
            ("then aws-authentication and oauth2-generator", AuthContext(authenticated=True, previous=AuthContext(authenticated=True, previous=self.jwt))),
        ]:
            with self.subTest(name):
                self.assertIs(self.jwt, caller_layer(head))

    def test_no_caller(self):
        self.assertIsNone(caller_layer(None))
        self.assertIsNone(caller_layer(AuthContext(authenticated=True, auth_type="apikey")))
        self.assertIsNone(caller_layer(AuthContext(authenticated=False, caller=self.caller)))
        got, ok = resolve_caller(AuthContext(authenticated=True, auth_type="apikey"))
        self.assertFalse(ok)
        self.assertIs(CallerType.UNKNOWN, got.acting_type)

    def test_newer_caller_wins(self):
        newer = AuthContext(authenticated=True, caller=CallerContext(subject="bob"), previous=self.jwt)
        self.assertIs(newer, caller_layer(newer))

    def test_resolve_caller_returns_a_copy(self):
        got, ok = resolve_caller(AuthContext(authenticated=True, auth_type="apikey", previous=self.jwt))
        self.assertTrue(ok)
        self.assertEqual("ag", got.agent)
        self.assertEqual("alice", got.user)
        got.actor.subject = "changed"
        self.assertEqual("ag", self.caller.actor.subject)


if __name__ == "__main__":
    unittest.main()
