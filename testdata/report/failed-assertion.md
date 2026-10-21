# failed

**Result:** FAIL
**Duration:** 40ms

## Error

```
step 1: assertion failed
```

## Steps

| # | Dialog | Step | Duration | Result |
|---|--------|------|----------|--------|
| 0 |  | UAC -> UAS: INVITE | 2ms | pass |
| 1 | call | UAS -> UAC: 200 OK | 30ms | FAIL: assertion failed |

## Assertions

| # | Dialog | Assertion | Expected | Actual | Result |
|---|--------|-----------|----------|--------|--------|
| 1 | call | header | tag equals abc&#124;def | xyz | FAIL: expected abc&#124;def, got xyz |
