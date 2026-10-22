<!-- sipmaid plan report; rewritten by each run -->
# Plan microsoft

**Result:** FAIL
**Phase:** complete

```mermaid
flowchart LR
  %% @name microsoft
  %% @setup.run pee.provision
  setup(["Provision"])
  opt["OPTIONS"]
  %% @run ../tests/options.md
  xms["X-MS-SBC"]
  %% @run ../tests/x-ms-sbc.md
  rated{{"Rated report"}}
  %% @check pee.assert {"mode": "assert-rated-report"} after=x-ms-sbc
  more[["More"]]
  %% @include more.md
  teardown(["Teardown"])
  setup --> opt --> xms --> rated --> more --> teardown
  classDef sipmaid_pass fill:#1f6f43,stroke:#2ea043,color:#fff
  classDef sipmaid_fail fill:#8b1e1e,stroke:#f85149,color:#fff
  classDef sipmaid_skip fill:#3d3d3d,stroke:#8b949e,color:#ccc,stroke-dasharray:4 3
  class setup,opt,more,teardown sipmaid_pass
  class xms sipmaid_fail
  class rated sipmaid_skip
```

| Node | Include | Source node | Ref | Status | Duration | Reason |
|---|---|---|---|---|---|---|
| setup | | | | passed | |  |
| opt |  |  | ../tests/options.md | passed | 1.2s |  |
| xms |  |  | ../tests/x-ms-sbc.md | failed | 900ms | assert header.X-MS-SBC: absent |
| rated |  |  | pee.assert | skipped |  | after=x-ms-sbc: the scenario failed |
| more | more.md | hold | ../tests/hold.md | passed | 8.7s |  |
| more | sub/cdr.md | cdr | pee.assert | passed | 40ms |  |
| teardown | | | | passed | |  |
