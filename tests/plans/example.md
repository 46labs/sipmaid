# Example plan

One provision, two calls, a check after the first, and an included plan.
`TestPlans` registers `example.provision`, which returns the `uac` and `uas`
binds, and `example.verify`.

```mermaid
flowchart LR
  %% @name example
  %% @setup.run example.provision
  %% @setup.params example-trunks
  %% @on_failure stop

  setup(["Provision"])

  call["Basic call"]
  %% @run scenarios/plan-call.md
  verified{{"Verify"}}
  %% @check example.verify after=plan-call
  ringing["Ringing call"]
  %% @run scenarios/plan-call-ringing.md
  more[["More"]]
  %% @include more.md

  teardown(["Teardown"])

  setup --> call --> verified --> ringing --> more --> teardown
```

```json example-trunks
{"trunk_groups": [{"name": "loopback", "transport": "udp"}]}
```
