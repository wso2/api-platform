# Router access logs

The router writes one line to the `gateway-runtime` container's standard output for every request, whichever API it is for and whether or not the request reached a backend. Use it to find out who answered a request and, when the answer is an error, where to look first.

The log is on by default. The default format is text. For named fields, set the JSON format in `config.toml`:

```toml
[router.access_logs]
format = "json"
```

## Find out who returned an error

Start with `respCdDtl`, the response code details:

| `respCdDtl` | Who decided the response | Where to look first |
|---|---|---|
| `policy_response{<policy>}` | The named policy | `respCd`. Below 400, this is a normal answer, such as a cached response, a CORS preflight or a redirect. At 400 or above, look at the named policy, or at `origRespCd` if that is 400 or above |
| `policy_response{<policy>\|fault}` | The named policy. It declared a failure, but the client got a status below 400 | The named policy, or `origRespCd` if that is 400 or above |
| `gateway_error{<reason>}` | The gateway refused the request, or failed | The reason, then the gateway log |
| `via_upstream` | The backend | The backend |
| `ext_proc_error_...` | The router, because the policy engine failed or didn't answer in time | The gateway log and the health of the `gateway-runtime` container, not the backend |
| Anything else, such as `upstream_reset_before_response_started{...}` | The router, usually because it couldn't reach the backend | `respFlg` and the backend's availability |

The `|fault` mark is there because the status hides the failure. For example, a guardrail cut a streamed response after its 200 was sent, or a policy sent an error inside a 200. At 400 or above there is no mark, because `respCd` already shows the error.

To find every error that a policy returned, look for `policy_response` with a `respCd` of 400 or above, and for `|fault`.

The JSON format adds these fields:

| Field | What it holds |
|---|---|
| `plcy` | The policy that decided the response |
| `plcyPhase` | The phase it ran in: `request_headers`, `request_body`, `response_headers`, `response_body`, or `response_body_stream` when it cut a streamed response |
| `origRespCd` | The status the backend or the router sent, when the gateway then decided the response. It can equal `respCd` |
| `replyOwner` | The Envoy filter that replied in place of the backend: `api_platform.policy_engine.envoy.filters.http.ext_proc` for a policy or the gateway, `envoy.filters.http.router` for the router. `null` when the backend's response was sent, even with a changed status |

They are `null` when they don't apply. An ordinary backend response has none of them.

When a policy returned an error, `origRespCd` separates two cases that look alike:

- **Below 400:** the backend was fine, and the policy turned its response into an error.
- **400 or above:** the backend, or the router trying to reach it, had already failed before the policy ran.

### Example

A response guardrail rejects a successful backend response. The client gets a 422, and the backend sent a 200:

```json
{
  "respCd": 422,
  "respCdDtl": "policy_response{word-count-guardrail}",
  "plcy": "word-count-guardrail",
  "plcyPhase": "response_body",
  "origRespCd": 200,
  "upHost": "10.0.0.7:9080",
  "replyOwner": null
}
```

## Which policy is named

The log names the policy that decided the **status**:

- A policy that replies itself is named.
- When several policies set the status of a backend response, the last one to do so is named.
- A policy under `faultPolicies` is named only when no other policy set the status. A formatter that reshapes a guardrail's rejection doesn't replace the guardrail's name.
- A policy that changes only headers or the body isn't named. The status is still the backend's.

So an empty `plcy` means that no policy decided the status. It doesn't mean that no policy ran, or that a conversion worked. For what each policy did, use traces: the `wso2.policy.action` attribute of a policy's span is `allow`, `modify` or `deny`.

A custom policy must set a status, or declare the failure with `IsFault`, for its error to be named. One that only writes an error into the body looks like any other edit. One that sends the error with a status below 400 must declare it, or the line looks like a normal answer. See [Fault policies](fault-policies.md).

## Limits

- A call to an LLM proxy passes through the gateway twice, so it writes two lines with the same `reqId`. When the provider's policy rejects it, the provider's line names the policy, and the proxy's line says `via_upstream`, because the provider is its backend.
- If a policy crashes, the line says `gateway_error{policy_error}` and doesn't name the policy. The gateway log does.
- A policy that ends a stream normally, for example after the last event, isn't named. Only a cut that the policy declares a failure is.
- When a policy decides the response to a request that the router couldn't deliver, its label replaces Envoy's reason in `respCdDtl`. `respFlg` still shows the connection failure.

## Your own format

`json_fields` in your configuration is merged with the default fields, so you get the fields above alongside your own. `text_format` replaces the default line.

If you set `respCdDtl` or `text_format` yourself with `%RESPONSE_CODE_DETAILS%`, you get only Envoy's value. It is correct when a policy replies itself, but it says `via_upstream` for a backend response that a policy rejected. To show the gateway's label there too, copy the `respCdDtl` value from [`config-template.toml`](../../gateway/configs/config-template.toml).
