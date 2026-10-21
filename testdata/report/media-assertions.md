# media

**Result:** FAIL
**Duration:** 1.5s

## Steps

| # | Dialog | Step | Duration | Result |
|---|--------|------|----------|--------|
| 0 |  | UAC -> UAS: INVITE | 2ms | pass |
| 1 |  | UAC / UAS: media | 1.2s | FAIL: assertion failed |

## Assertions

| # | Dialog | Assertion | Expected | Actual | Result |
|---|--------|-----------|----------|--------|--------|
| 1 |  | media | srtp equals sdes | sdes | pass |
| 1 |  | media | crypto equals AES_CM_128_HMAC_SHA1_80 | AES_CM_128_HMAC_SHA1_80 | pass |
| 1 |  | media | codec equals PCMU | PCMU | pass |
| 1 |  | media | bidirectional equals true | true | pass |
| 1 |  | media | ssrc_stable equals true | true | FAIL:  |

## Media

| Dialog | Participants | Duration | Bidirectional | SSRC Stable | SRTP | Codec | Audio Score |
|--------|-------------|----------|---------------|-------------|------|-------|-------------|
|  | UAC / UAS | 1.2s | yes | no | sdes AES_CM_128_HMAC_SHA1_80 | PCMU | 0.00 |
