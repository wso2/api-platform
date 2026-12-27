# Router access logs

The router writes one line to the `gateway-runtime` container's standard output for every request, whichever API it is for and whether or not the request reached a backend. Only the gateway's own health checks, under `/_gateway-health`, are left out. Use the log to find out who answered a request and, when the answer is an error, where to look first.

The log is on by default. The default format is text, or JSON with the Helm chart. For named fields, set the JSON format in `config.toml`:

```toml
[router.access_logs]
format = "json"
```

With the Helm chart, set `gateway.config.router.access_logs.format`.

## Find out who returned an error

Start with `gwDtl`, the gateway's own details. It has a value when a policy or the gateway decided the response. In the text format, it is the last value of the line, and `-` means `null`.

| `gwDtl` | Who decided the response | Where to look first |
|---|---|---|
| `policy_response{<policy>}` | The named policy | `respCd`. Below 400, this is a normal answer, such as a cached response, a CORS preflight or a redirect. At 400 or above, look at the named policy, or at `origRespCd` if that is 400 or above |
| `policy_response{<policy>\|fault}` | The named policy. It declared a failure, but the client got a status below 400 | The named policy, or `origRespCd` if that is 400 or above |
| `gateway_error{<reason>}` | The gateway refused the request, or failed | The reason, then the gateway log |
| `null` | The backend or the router | `respCdDtl`, as shown in the next table |

When `gwDtl` is `null`, look at `respCdDtl`. It holds Envoy's own response code details:

| `respCdDtl` | Who decided the response | Where to look first |
|---|---|---|
| `via_upstream` | The backend | The backend |
| `direct_response` with a 404 | The router, because no API operation matches the request | The request's host, method and path, and the context and operations of the API |
| `ext_proc_error_...` | The router, because the policy engine ended the call with an error or didn't answer in time | The text in braces, if there is any. It can be about the message itself, such as a compressed body that is over the size limit or can't be decoded. Otherwise, the gateway log and the health of the `gateway-runtime` container |
| Anything else, such as `upstream_reset_before_response_started{...}` | The router, usually because it couldn't reach the backend | The value itself, then `respFlg` and the backend's availability |

**When `gwDtl` has a value, `respCdDtl` doesn't say who decided the response.** Envoy doesn't know what a policy did. It leaves the field empty when a policy or the gateway replied itself, and it says `via_upstream` for a backend response that a policy rejected.

There is one case where it still helps. When the router couldn't reach the backend and a policy then changed the router's reply, the field holds the router's reason, such as `upstream_reset_before_response_started{...}`. Look at the backend first then, not at the policy.

The `|fault` mark is there because the status hides the failure. For example, a guardrail cut a streamed response after its 200 was sent, or a policy sent an error inside a 200. At 400 or above there is no mark, because `respCd` already shows the error.

To find the errors that policies returned, look for `policy_response` in `gwDtl` with a `respCd` of 400 or above, and for `|fault`. This misses an error that a policy didn't declare and that was then sent with a status below 400.

The JSON format has these fields as well:

| Field | What it holds |
|---|---|
| `plcy` | The policy that decided the response |
| `plcyPhase` | The phase it ran in: `request_headers`, `request_body`, `response_headers`, `response_body`, or `response_body_stream` when it cut a streamed response |
| `origRespCd` | The status the backend or the router sent, when the gateway then decided the response. It can equal `respCd` |
| `replyOwner` | The Envoy filter that replied in place of the backend: `api_platform.policy_engine.envoy.filters.http.ext_proc` for a policy, the gateway or an `ext_proc_error_...`, and `envoy.filters.http.router` for the router. If the router replied first and a policy then replaced that reply, it still names the router. `null` when the backend's response was sent, even with a changed status, and for a few replies that Envoy sends itself, such as `response_payload_too_large`. `respCdDtl` shows those |

They are `null` when they don't apply. An ordinary backend response has none of them.

When a policy returned an error, `origRespCd` separates two cases that look alike:

- **Below 400:** the backend was fine, and the policy turned its response into an error.
- **400 or above:** the backend, or the router trying to reach it, had already failed before the policy ran. `replyOwner` is `envoy.filters.http.router` when it was the router.

### Example

A response guardrail rejects a successful backend response. The client gets a 422, and the backend sent a 200:

```json
{
  "respCd": 422,
  "respCdDtl": "via_upstream",
  "gwDtl": "policy_response{word-count-guardrail}",
  "plcy": "word-count-guardrail",
  "plcyPhase": "response_body",
  "origRespCd": 200,
  "upHost": "10.0.0.7:9080",
  "replyOwner": null
}
```

## Which policy is named

The log names the policy that decided the response:

- A policy that replies itself is named.
- For a backend response, it is the last policy that set a status or declared a failure. Setting the status that the backend had already sent counts.
- A policy under `faultPolicies` is named only when no other policy set the status or declared a failure. A formatter that reshapes a guardrail's rejection doesn't replace the guardrail's name.
- A policy that changes only headers or the body, and declares no failure, isn't named. The status is still the backend's.
- A name that starts with `wso2_apip_sys_` or `choreolabs_apip_sys_` is a policy that the gateway attaches itself, so you won't find it in the API definition. For example, `choreolabs_apip_sys_ai_cost` refuses calls once an [AI budget](ai-cost-management.md) is used up.

[Traffic logs and analytics](fault-policies.md#what-analytics-records-about-a-failure) can name another policy for the same request. They name the first one that set a status of 400 or above or declared a failure.

An empty `plcy` means that no policy decided the response. It doesn't mean that no policy ran, or that what a policy did was right. For what each policy did, use traces: the `wso2.policy.action` attribute of a policy's span is `allow`, `modify` or `deny`. The span of a policy under `faultPolicies` doesn't have it.

A custom policy must set a status, or declare the failure with `IsFault`, for its error to be named. One that only writes an error into the body looks like any other edit. One that sends the error with a status below 400 must declare it, or the line looks like a normal answer. See [Fault policies](fault-policies.md).

## Limits

- A call to an LLM proxy passes through the gateway twice, so it writes two lines with the same `reqId`. When the provider's policy rejects it, the provider's line names the policy. The proxy's line doesn't, because the provider is its backend.
- When a policy crashes, the line says `gateway_error{policy_error}` and doesn't name the policy. The gateway log does. A crash in a policy under `faultPolicies` changes nothing in the line.
- A policy written in Python is different. When it fails, for example because it raises an exception, or because the Python executor is overloaded or doesn't answer in time, the client gets a 500 and the line names the policy. The gateway log shows the reason. If the policy was processing a streamed body, nothing in the line shows the failure: a request goes on without the policy, and a response is cut short.
- A policy that ends a stream is named only when it declares a failure. Ending it normally, for example after the last event, is not one.
- Envoy answers a gRPC request (`Content-Type: application/grpc`) with a 200 and puts the error in the `grpc-status` header. So `respCd` is 200 even when a policy refuses the request. The label has the `|fault` mark if the policy declared the failure.
- When Envoy refuses a change that a policy made, such as a header value with a line break, the client gets a 500, and `respCdDtl` says why, for example `header_mutation_set_contains_invalid_character`. `gwDtl` is `null` unless a policy also set the status or declared a failure, and the policy it then names may not be the one whose change Envoy refused. Check the policies that set headers.

## Your own format

`json_fields` in your configuration is merged with the default fields, so you get the fields above alongside your own.

`text_format` replaces the default line. To show who decided the response in a line of your own, add this value to it:

```text
%DYNAMIC_METADATA(api_platform.policy_engine.envoy.filters.http.ext_proc:response_origin:detail)%
```
