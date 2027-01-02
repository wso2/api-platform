# Find where a slow request spent its time

The router's access log has the times you need to tell a slow policy from a slow backend. Use the JSON format, which has a name for each value:

```toml
[router.access_logs]
format = "json"
```

The Helm chart uses JSON by default. Elsewhere the default is text, which has no policy times.

## The fields

| Field | Unit | What it measures |
|---|---|---|
| `dur` | ms | The whole request |
| `reqDur` | ms | Receiving the request from the client |
| `reqTxDur` | ms | From the start until the whole request was sent to the backend |
| `upSvcT` | ms | The backend, until its response headers arrived. Includes connecting to it |
| `respTxDur` | ms | From the first byte of the backend's response until the last byte was sent to the client |
| `polReqHUs` | µs | Policies, on the request headers |
| `polReqBUs` | µs | Policies, on the request body |
| `polRespHUs` | µs | Policies, on the response headers |
| `polRespBUs` | µs | Policies, on the response body |

The policy times are in **microseconds**: `"polReqBUs": "102988"` is 103 ms.

## Read a line

1. Add `polReqHUs` and `polReqBUs`. This is the time the request spent in policies.
2. Look at `upSvcT`. This is the time the backend took to start its response.
3. Add `polRespHUs` and `polRespBUs`. This is the time the response spent in policies.

The largest of the three is the place to look first. Always add both parts of a step. A policy that reads the body, such as a guardrail, spends its time in the body part, so the header part alone makes it look fast.

If `respTxDur` is much larger than the response policy time, the backend sent its body slowly, or the client read it slowly. This is normal for a streamed response.

In this example, a request policy took 103 ms, the backend 70 ms and a response policy 58 ms:

```json
{
  "dur": 233,
  "upSvcT": "70",
  "polReqHUs": "907",
  "polReqBUs": "102988",
  "polRespHUs": "449",
  "polRespBUs": "57826"
}
```

## When a field is `null`

A time is `null` when that step did not run:

| Request | Policy times that are `null` |
|---|---|
| No API serves the path | All four |
| The API has no policies, and the gateway skipped the policy engine | All four |
| No policy reads the body | `polReqBUs`, `polRespBUs` |
| A policy refused or answered the request | `polRespHUs`, `polRespBUs` |

When the backend of an API with policies cannot be reached, the response times still have values, because the policies also run on the router's error response.

A body time does not always mean that a policy read the body. The gateway also reads it for some of its own features, such as GenAI tracing for LLM and MCP traffic, and returning router errors in the OpenAI format on LLM routes.

## Limits

- Each time is for all the policies in that step together. To see each policy, use traces.
- The times include the trip from the router to the policy engine and back, so a step with almost nothing to do still takes some time, usually less than 2 ms.
- When the policy engine does not answer in time, the step it was in shows the whole wait.
- For a streamed body, the body time is the sum over its chunks. It is approximate when chunks arrive faster than the policies process them.
- A call to an LLM proxy passes through the gateway twice and writes two lines with the same `reqId`. In the proxy's line, `upSvcT` includes the provider's policies. Use the provider's line for the backend's own time.
