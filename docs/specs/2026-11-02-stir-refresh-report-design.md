# STIR interop, session refresh and Call-IDs in the run report

## Goal

Six fixes, found testing a carrier switch (PeerEdge) end to end:

1. A strict verifier (OpenSIPS) rejects the PASSporTs sipmaid signs.
2. STIR settings cannot come from a setup hook.
3. sipmaid's verifier rejects real STIR certs: it requires an EKU no
   standard defines, verifies the leaf without its intermediates, and binds
   the originating number to From only.
4. A session refresh whose `o=` version was bumped is never answered, and the
   call ends on the peer's 408 (the failure behind #65).
5. A consumer of `--json` cannot find a functional scenario's calls in the
   system under test's records (CDRs, captures): the report names no Call-ID.
6. A stall of the sipmaid process counts as network jitter: its sender
   writes frames late, and `rtp_continuous` and `rtp_max_gap` measure that
   lateness as transit (a 250 ms freeze fails `TestRun_RTPMaxGapPause` on
   main every time).

## Design

### 1. Canonical PASSporT

- RFC 8225 §9 serializes claims with keys in lexicographic order; sipmaid
  marshals `iat, orig, dest, attest, origid` in struct order
  (`pkg/stirshaken/passport.go:54`).
- RFC 8224 §8.3 signs a TN in canonical form: visual separators and the
  leading `+` removed, `#` and `*` kept. `stirTN` (`diago_stir.go:323`)
  turns a digit-only user into `+E164`, and that `+` goes into the claim.
- ATIS-1000074 §5.2.3 requires `attest` and `origid` (a UUID, RFC 8588 §5)
  in a SHAKEN PASSporT; sipmaid sends no `origid` unless set, and its
  verifier accepts a `ppt=shaken` token missing either
  (`passport.go:65`, `:218`).

`pkg/stirshaken` owns the form: `Sign` writes lexicographic keys, canonical
TNs, and a random `origid` when attested and unset. Verification rejects a
`ppt=shaken` token missing `attest` or `origid`, and binds TNs in canonical
form (`diago_stir.go:259`, `:307`), so a peer signing either form verifies.

### 2. `{var}` in STIR settings

`stir_key`, `stir_cert`, `stir_cert_url`, `stir_trust_anchors` and
`stir_attest` join `Participant.Settings()`. `stir_attest` is upper-cased
after resolution, not at parse (`parser.go:555`), so `{attest}` resolves.

### 3. Certificate verification

- **No EKU requirement.** `STIRShakenEKU` is `1.3.6.1.5.5.7.3.30`,
  `id-kp-bgpsec-router` (RFC 8209 §3.1.3.2). RFC 8226 defines no EKU. The
  check, and the constant tests stamp onto their certs, go, with no option.
- **Intermediates.** The x5u resource carries the leaf and its
  intermediates (ATIS-1000080). `HTTPFetchCert` keeps the first PEM block
  only (`identity.go:121`), and `Verify` passes roots alone, so a leaf issued
  by an intermediate fails. Fetchers (`HTTPFetchCert`, `FileFetchCert`)
  return the chain, `Verify` takes the rest as intermediates, and a signing
  participant's `stir_cert` may be a bundle: its local x5u serves the whole
  bundle (`diago_stir.go:41`, `:215`).
- **The x5u fetch** (ATIS-1000074 §5.3.1): `https` on port 443 or 8443, no
  userinfo, query or fragment, no redirects, a timeout, a bounded body, and
  a non-200 status is an error. A fetched chain is cached per
  `Cache-Control` (24 hours without one), never past its leaf's
  `NotAfter`. Private destinations are allowed: test labs serve certs from
  them. Tests keep their in-memory fetcher.
- **Originating number** (ATIS-1000074 §§5.2.2, 5.3.1): signing takes the
  first P-Asserted-Identity holding a TN, else From; verification tries each
  P-Asserted-Identity TN (two at most), then From, until one matches.
  Canonical form throughout.

### 4. TNAuthList and the SPC

A SHAKEN cert carries the TNAuthList extension (RFC 8226 §9, id-pe-26).
RFC 8226 allows SPCs, TN ranges and single TNs; the SHAKEN profile
(ATIS-1000080 §6.4.1.2) requires exactly one SPC entry, upper-case letters
and digits, and no TN or range. Verification fails a SHAKEN cert whose
TNAuthList is missing, malformed, or breaks that profile, and the result
exposes the SPC: `%% @assert.identity.spc equals 1234`. A CA on the
verified path that carries a TNAuthList bounds the leaf: the leaf's SPC
must be in it (RFC 8226 §9).

### 4a. Certificate profile and revocation

ATIS-1000074 §5.3.1(2)-(5) has the verifier check the leaf against the
ATIS-1000080 §6.4.1 profile and its revocation status:

- **Profile:** Key Usage present with `digitalSignature`, a CRL
  Distribution Points extension, Certificate Policies with the SHAKEN
  policy, and the subject and TNAuthList naming the same SPC.
- **Revocation:** the CRL at the leaf's distribution point, fetched under
  the x5u rules above and cached until its `nextUpdate`, its signature
  verified against the issuing chain. A revoked leaf, or a CRL that cannot be
  fetched or verified, fails verification. So does a CRL that is no proof
  the cert is clean: a delta CRL, or a CRL or distribution point limited to
  some revocation reasons (RFC 5280 §§4.2.1.13, 5.2.4, 5.2.5).

Test certs gain these fields and a CRL the in-memory fetcher serves.

### 5. Refresh with a bumped version

`@session.refresh answer` answers an offer whose `o=` session id and version
repeat the committed description's (RFC 3264 §8). It also answers one with
the same session id, a higher version and `sameAudio` true against the
committed description: session lines equal apart from `o=`, the first audio
section equal (`media_exchange.go:412`). This is an interop rule, not RFC
3264's: a media anchor between a peer and sipmaid bumps the version when the
body it forwards differs from the last, though the media does not (#65). The
committed description is snapshotted with the origin key, before the
request's own processing (`refresh.go:56`).

### 6. `@assert.refreshes`

A test-level assertion on the number of refreshes answered without a step:
`%% @assert.refreshes count 2` or `range >=1`. It needs its own placement
(today only `@assert.every` is test-level, `parser.go:99`), a numeric
evaluator, and a result row with no step. It is judged after the audit quiet
period, so a refresh arriving late in the run counts.

### 7. Call-IDs in the JSON report

A functional scenario lists its controlled participants' dialogs:
`dialogs: [{participant, dialog, call_id}]`, ordered by participant then
dialog name, omitted when empty. A forked branch shares its parent's
Call-ID and is listed once. Collected for passing and failing scenarios
alike. Benchmarks are out: their calls carry no dialog record.

### 8. Sender lateness is not transit

Transit is kernel arrival minus RTP-timestamp time
(`pkg/media/continuity.go:181-188`), so a frame sipmaid itself writes late
reads as delay on the path. Each scheduled frame carries its due time
(`media.go`, `dtmf_opus.go`) to `rtpPath.WriteRTP`; the write next to the
UDP `WriteTo` records `actual - due` per packet, keyed by SSRC, sequence,
timestamp and payload type. A receiver in the same run that finds the
packet's record, by that key or the same key with another SSRC, feeds
`rtp_continuous` and `rtp_max_gap` the arrival less that lateness. A planned
gap (`playGap`) and a burst (`playBurst`) keep their due times, so they stay
gaps and jitter. A packet with no record, from an external peer or a DUT
that renumbers, is not corrected. Learning a renumbering offset is left
until a DUT needs it.

## Out of scope

Signing a response as a STIR signing service: a scenario attaches a
pre-built `Identity` header with `@header`. REGISTER identity options.
PASSporT
extensions other than SHAKEN (`div`, `rcd`). Call-IDs for benchmark calls.

## Phases

1. Canonical PASSporT, `{var}` in STIR settings.
2. Certificate verification: no EKU requirement, intermediates, the x5u
   fetch, the originating number from P-Asserted-Identity.
3. TNAuthList and `@assert.identity.spc`.
4. Certificate profile and revocation.
5. Refresh with a bumped version.
6. `@assert.refreshes`.
7. `dialogs` in the JSON report.
8. Sender lateness subtracted from transit and gaps.

## Decisions

- EKU: no requirement and no option (user, 2026-11-02: "delete the
  requirement then and stay compliant"). The OID checked is not a STIR one and
  no standard defines one, so `stir_eku=required` would require nothing real.
- Full ATIS-1000080 profile and CRL revocation (user, 2026-11-02: "i want
  compliance"): a run against real certs fetches the CA's CRL.
- A required refresh is an assertion, not a `@session.refresh` mode:
  annotations configure, assertions judge.
- The report key is `dialogs`: one entry per dialog, and "calls" already
  means benchmark calls in the report.
- No response signing: attaching a header covers the tests that need one.
