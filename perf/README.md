# Dashboard performance budgets

[budgets.json](budgets.json) defines upper limits for dashboard performance.
The Go test serves the fixture in fresh test processes. It checks these
ceilings and the tolerance band around each route's fixture baseline.

| Ceiling | Measurement |
|---|---|
| `cold_ms` | Time to handle the first request to a route. |
| `server_p95_ms` | 95th-percentile handler time over the recent sample window. |
| `response_bytes` | Largest response body in the sample window, measured without compression. |

The browser budgets below are targets. The Go fixture test validates their
names and measures only server behavior.

| Ceiling | Measurement |
|---|---|
| `lcp_ms` | Largest Contentful Paint, in milliseconds. |
| `inp_ms` | Interaction to Next Paint, in milliseconds. |
| `tbt_ms` | Total Blocking Time, in milliseconds. |
| `page_bytes` | Total page transfer size. |
| `frame_p95_ms` | 95th-percentile animation frame duration. |
