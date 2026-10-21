# dialogs

**Result:** PASS
**Duration:** 80ms
**Dialogs:** a, b, unused

## Steps

| # | Dialog | Step | Duration | Result |
|---|--------|------|----------|--------|
| 0 | a | UAC -> UAS: INVITE | 1ms | pass |

## Dialog Transitions

| Dialog | Transitions |
|--------|------------|
| a | init -> dialing -> answered -> terminated |
| b | init -> dialing -> failed |
