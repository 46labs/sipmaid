# sipmaid simplification pass: design

Status: Implemented in `7a720f4` (#46, v0.1.53); follow-ups queued in G. v3, 2026-10-17. Branch `refactor/simplify`, from `615d561` (`feat/cert-unblock`, PR #45).

## Goal

Shrink sipmaid without changing what a scenario means or what goes on the wire:
remove duplicated code, replace hand-rolled code with the standard library or
the libraries already imported, delete surface nobody uses, split the functions
nobody can hold in their head, and cut comments that record review history
instead of describing the code. Each phase is one commit with the full suite
green, reviewed by Codex before it lands.

## Constraints

- Behavior freeze. Every scenario in `tests/` (37), `e2e/tests/` (41) and PEE
  `~/.local/dev/pee/e2e/sip` (189: 169 `.md` and 20 `.md.pending`) parses,
  validates and runs as before. Wire
  output changes only where a Decision below says so.
- Public Go surface PEE imports stays: `sipmaid.Run`, `RunOption`, `WithTags`,
  `WithJSON`, `WithBenchmarkCPS`, `WithBenchmarkCalls`, `WithBenchmarkDuration`,
  `RegisterSetup`, `ParseTags`; packages `pkg/assert`, `pkg/parser`,
  `pkg/setup` (`SetupResult`, `Func`), `pkg/stirshaken`, `pkg/types`,
  `pkg/variables` (`New`, `Variables`). PEE's Go code references none of the
  fields or keys in table A, so a D1 removal can only affect PEE scenarios;
  the corpus check in F covers those.
- Gates per phase: `go vet ./...`, `golangci-lint run`, `go test -race ./...`,
  `go test -tags integration ./... -race`, `just -f e2e/justfile test` run on
  its own (not beside the race suite), Codex review of the uncommitted diff.
- Removing a scenario-visible feature is a user decision (see Decisions). The
  rest of this document is plumbing and needs no approval beyond the phase gate.
- Implementers: a finding's `file:line` is from `615d561`; re-locate after
  earlier phases move code.

## Baseline (615d561)

| Measure | Value |
|---|---|
| Go, non-test | 28,506 lines; `pkg/endpoint` 11,652 (`diago.go` 6,492), `pkg/runner` 3,251, `pkg/dialog` 2,124, `pkg/media` 1,779, `pkg/assert` 1,633, `pkg/parser` 1,484, `pkg/validate` 1,254, root 980 |
| Go, test | 34,461 lines |
| Comment lines, non-test | 6,473 (23%); `diago.go` 2,019 (31%), `diago_sdp.go` 46%, `capture.go` 43%, `media/dtmf.go` 48% |
| Comment lines naming review rounds (`codex`, `cluster N`, `Round N`, `BLOCKER`, `HIGH`, `MEDIUM`, `B4`, `M1`, `diago v0.28.0`) | 226 in 22 files |
| Functions | 977; 11 over 200 lines, 10 between 100 and 200 |
| `go fix -diff ./...` | 89 hunks in 20 files |
| `golangci-lint` with `dupl`, `gocognit`, `goconst`, `gocritic`, `modernize`, `revive` | dupl 93 (10 non-test), gocognit > 20: 56, goconst 249, gocritic 204 (hugeParam 105), modernize 64, revive missing-doc 104 |
| `time.Sleep` | 6 in production, 37 in tests |
| Statement coverage, default build, `-coverpkg=./...` | 83.3%; `pkg/endpoint/session.go` 42 funcs at 0%, `pkg/endpoint/endpoint.go` Mock 12 at 0% |

## Findings

### A. Surface with no user

Scenario usage counted over sipmaid (`tests/`, `e2e/tests/`: 78 files) and PEE
`e2e/sip` (247 files: 189 scenarios, 56 generated reports under `results/`,
2 READMEs), case-insensitive.

| Surface | Code | Users | Proposal |
|---|---|---|---|
| `carrier_profile=` / `profile=`, `Participant.CarrierProfile`, `Reliable100relSet`, `ApplyCarrierProfile`, `WebexProfileSuppresses100rel` | `pkg/types/types.go:204-284`, `pkg/parser/parser.go:678-691`, `pkg/endpoint/diago.go:945-948,3540,3691` | 0 scenarios, not in README | Remove. `reliable100rel=true` stays (1 scenario, README line 840). Decision D1 |
| `@media.threshold`, `@media.direction`, `@media.duration` | `pkg/parser/parser.go:855-871`, `pkg/runner/runner.go:1259-1263` | 0 scenarios, not in README. `@media.playCount` sat in this row in v1 by mistake: 8 sipmaid and 13 PEE scenarios use it and `runner.go:1104` honors it; it stays | Keep the `@media <dir> <dur>` shorthand. Decision D1 |
| `@media.sample_rate`, `MediaDefaults.SampleRate` | `pkg/parser/parser.go:498-500`, `pkg/types/types.go:289` | 0; never read; not in README | Decision D1 |
| `@ramp`, `RampConfig`, `BenchmarkConfig.RampUp`, limiter ramp goroutine | `pkg/parser/parser.go:558-560,1174-1201`, `pkg/runner/benchmark.go:94-116`, `pkg/types/types.go:629,639-645` | 0 (PEE bench uses `@tier`); README line 551 | Decision D1 |
| `@call.duration`, `DurationRange` | `pkg/parser/parser.go:561-563,1238-1259`, `pkg/runner/benchmark.go:314-321` | 0 | Decision D1 |
| `@cseq`, `Step.CSeqOverride`, `applyCSeqOverride` | `pkg/parser/parser.go:141-152,695-721`, `pkg/endpoint/diago.go:4677-4685`, `pkg/types/types.go:347-353` | 0; not in README | Decision D1 |
| `@body`, `@body_type`, `Step.Body`, `Step.BodyType` (second body model beside `StructuredBody`) | `pkg/parser/parser.go:745-748`, `pkg/endpoint/diago.go:5722-5725`, `pkg/runner/runner.go:1602-1604`, `pkg/types/types.go:319-320` | 0 scenarios; README line 166. `BodyType` is parsed and never read; a raw `@body` is sent with no Content-Type | Parse `@body` into `StructuredBody.Content`; drop the two fields. Decision D1 |
| `@body.sipfrag` | `pkg/parser/parser.go:765-780,1438-1455` | 0; README lines 155-166 describe sipfrag NOTIFY bodies, but the example at 166 writes `@body message/sipfrag SIP/2.0 100 Trying`, which sends that text as the body with no Content-Type | Keep; the README example becomes `@body.sipfrag 100 Trying` (phase 13) |
| `Endpoint.NegotiatedSDP` (alias of `RemoteNegotiatedSDP`) | `pkg/endpoint/endpoint.go:124,349`, `diago.go:5393`, `session.go:258` | `pkg/runner/runner.go:1413` | Replace the call, delete the method on all three |
| `Mock.RtpSession` | `pkg/endpoint/endpoint.go:284` | 0 | Delete |
| `dialog.Manager.Track`, `State.LastSentRSeq`, `SetCallID`, `SetRemoteTag`, `BranchTagForLabel`, `BindBranchLabel`, `Branches`, `WaitForPhase`, `PhaseTerminating`, `EventReferTimeout` | `pkg/dialog/manager.go:433-461,472-483,550-578`, `state.go:64-67,123,844-848,1025-1036,1065-1082` | Tests only. `WaitForPhase` 24 call sites in endpoint tests, `BranchTagForLabel` 8, `BindBranchLabel` 2, `Track` 1, `LastSentRSeq` 1; `SetCallID`, `SetRemoteTag`, `Branches` in-package dialog tests only; `PhaseTerminating` (alias) and `EventReferTimeout` none | Keep the first five as test seams (E relies on `WaitForPhase`); unexport the three in-package ones; delete the alias and the event |
| `SDPRoleFor` (4-arg wrapper), `Direction.String` | `pkg/endpoint/diago_sdp.go:24-33,116-118` | tests only | Delete; `SDPRoleForWithFlags` takes the name `SDPRoleFor` and tests pass the flag (phase 1) |
| `report.RampProfile`, `RampPoint` | `pkg/report/types.go:119,132-136` | never set | Delete |
| `Participant.SendCN` / `SRTPRekey` copied from `MediaDefaults` | `pkg/types/types.go:177,181`, `run.go:469-475,946-957`, `pkg/validate/validate.go:209` | internal | One `inheritDefaults(td)` before the benchmark branch: rekey for both paths, CN only when `td.Benchmark == nil`, as the two loops do today (`run.go:233` vs `:465`; a benchmark endpoint's CN generator would read `d.currentCall`, `comfort_noise.go:97`). Phase 4: done |

Test seams that look dead from `main` and stay: `WithOutput`, `capture.NewWriter`,
`stirshaken.FileFetchCert`, `variables.Get`/`Merge`, `endpoint.Mock`.
`stir_*` participant attributes have no scenario user but are documented and
integration-tested; out of scope.

### B. Hand-rolled code with a library or shared equivalent

| Code | Replace with |
|---|---|
| `containsString` `pkg/endpoint/diago.go:3705` (comment: "pre-1.21 builds"; go.mod is 1.26) | `slices.Contains` |
| `uint32ToDecStr` `diago.go:3603` | `strconv.FormatUint` at the two call sites |
| Three SDES suite tables that disagree: `srtpAlgFromString` `diago.go:5938` (5 suites, 46-line switch), `srtpSuites` `rtptransport.go:339` (7, with diago's `AES_CM_256` spelling), `srtpKeySalt` `pkg/assert/sdp.go:108` (9: adds `F8_128` and `AES_192`, which pion cannot run but a DUT may offer) | One `sdp.Suites map[string]Suite{KeyLen, SaltLen, Profile}`, `Profile` zero for the assertion-only suites; the transport rejects a zero profile, the assertion reads the lengths. Phase 2: `Profile` is pion's `srtp.ProtectionProfile`; `sdesProfile` falls back to AES_CM_128_HMAC_SHA1_80 for an unknown or zero one, as before |
| `reasonPhrase` `diago.go:5884` (42-line switch) | `map[int]string` |
| Route-set reversal loops `diago.go:3353,3789` | `slices.Reverse` |
| Insert-at-index `diago.go:5797-5803` | `slices.Insert` |
| `atoi`/`atof` `pkg/parser/parser.go:1424-1432`, `atoiSafe` `pkg/runner/hostnet.go:83` | `atoiSafe` inlined at its three `/proc` reads (phase 1); `atoi`/`atof` stay as the parser's lenient reads, their callers shrink with D1 |
| Boolean parsing in four styles: `parser.go:501-521` (two 8-line switches, lenient `on/off/yes/no/1/0`), `flagOn` `:1322`, `strings.ToLower(v)=="true"` `:641` (`tls_insecure`, `true` only), `EqualFold(v,"true")\|\|v=="1"` `:673,675,685` (`rtcp_mux`, `cn`, `reliable100rel`), `strconv.ParseBool` `:851` | Two helpers that keep each key's accepted spellings: `strictBool` (`true`/`1`) and the lenient one for `@media.send_cn`; `tls_insecure` keeps `true` only. A per-key table test of accepted and rejected spellings. Widening a key (`rtcp_mux=yes` is false today, pinned at `parser_test.go:1786`) is a scenario change and is not done. Phase 4: `strictBool` and `lenientBool`; `tls_insecure`, `@media.echoMode` (`strconv.ParseBool`) and `@sdp.rtcp-mux` (anything but false) keep their single-site readings |
| `parseNoteAttribute` `parser.go:362-383` repeats `parseAttribute` `:341-357` | One `splitAttr(text)`. Phase 4: done |
| `parseAssertOpValue` `parser.go:1105-1140` 9-arm switch | `slices.Contains(knownOps, op)`. Phase 4: done |
| `parseAssertAnnotation` `parser.go:960-1099`: 9 branches building the same `AssertRule` | Prefix-to-domain table; `body.part` and `copies` stay special. Phase 4: `assertDomains`; `body`, `header`, `allow`, `ruri` and `copies` keep their own cases |
| `strings.Index(v, "-")` splits `parser.go:1184,1239` | `strings.Cut`. Phase 1 for the ranges; phase 4 for the `=` splits of `@media.play` and `@media.dtmf` |
| `{...}` substitution twice: `Runner.resolveDialogRefs` `pkg/runner/runner.go:1626-1661` (hand scanner plus a second scan for warnings), `Variables.Resolve` `pkg/variables/variables.go:37-48` (ReplaceAll per key); pattern already in `pkg/validate/validate.go:42` | One regexp substitution in `pkg/variables` taking a lookup func; runner passes `vars` then `dm.Resolve`. Phase 5: `variables.Substitute`; a reference starts with a letter or underscore, as validate's does, and the runner no longer warns about a `{msg.…}` reference, which resolves per message |
| `cseqMethod` `runner.go:1881` and `cseqMethodFromResponse` `diago.go:4906` | One. Phase 5: `assert.CSeqMethod` over the header text; the endpoint's reads its typed header's value through it |
| `sort.Strings`/`sort.Slice`/`sort.SliceStable`: `runner.go:1313,1338`, `stats.go:182,200`, `manager.go:240,257`, `dtmf_digits.go:38`, `report/run.go:362`, `report/benchmark.go:68` | `slices.Sort`, `slices.SortFunc`, `slices.SortStableFunc` |
| `itoa` `pkg/webrtc/transport.go:142`, `boolStr` `pkg/assert/identity.go:74`, `clampInt` and manual min `pkg/audio/compare.go:36-39,250` | `strconv.Itoa`, `strconv.FormatBool`, `min`/`max` |
| `HasSDPRTCPMux` byte scan `pkg/media/sdp_mux.go` | Deleted in phase 2; callers use `sdp.Has(body, "a=rtcp-mux")`, the audio section's or the session's exact line |
| Manual map copies `pkg/media/collector.go:165-172`, `pkg/variables/variables.go:54-57,72-76` | `maps.Clone`, `maps.Copy` |
| `go fix -diff` 89 hunks: `strings.Cut`, `strings.SplitSeq`, `for range n`, `slices.Contains`, `min`/`max`, `wg.Go`, `atomic.Int64`, `maps.Copy` | `go fix ./...` |
| SDP line splitting, six copies: `pkg/assert/sdp.go:56`, `pkg/webrtc/sdp.go:211`, `diago.go:5750` (`applySDP`), `:3302` (`directionIsHeld`), `pkg/endpoint/advertise.go:103`, `key_continuity.go:217,229`, `rtptransport.go:287` | `pkg/sdp.Split` for readers, `Split`/`Join` for rewriters. `Join` emits CRLF and drops blank lines (`sdp.go:53,70`), which `stampOrigin` and `setCN` already do to every body they touch; `advertiseSDPOrigin` and `applySDP` keep bytes today and would normalize an LF or blank-lined input. Decision D7. Phase 2: done; no `Lines` helper, every reader uses `Split` or `Scope` |
| `a=rtpmap` parsing, eight copies: `filterCodecs` `diago.go:5824`, `offeredCodecs` `media_exchange.go:349`, `audioCodecs` `key_continuity.go:145`, `cnPT` `comfort_noise.go:171`, `rtpmapTypes` `pkg/media/codec.go:21`, `PayloadClocks` `pkg/media/continuity.go:169`, `sdpCodec`/`sdpTelephoneEvent`/`sdpCN` `pkg/assert/sdp.go:249,295,342`, `telephoneEventRTPMap` regexp `dtmf_opus.go:140` | `sdp.Formats(section) []Format{PT, Name, Clock, Channels, Fmtp}` in `pkg/sdp`; callers filter. Phase 2: `Formats(body)` and `Section.Formats()`; a static type carries its RFC 3551 name and clock, so `PayloadClocks`, `TableFromSDP`, the codec assertion and `@sdp.codec` see it without an rtpmap, and `Section.Keep` is the one codec filter |
| `o=` line parsing, four copies: `advertiseSDPOrigin` `advertise.go:97`, `stampOrigin` `key_continuity.go:392`, `originID` `:556`, `originLine` `refresh.go:92` | `sdp.Origin` parse and format. Phase 2: `ParseOrigin`/`EditOrigin`, numeric ids only |
| `a=crypto` parsing, seven copies: `cryptoTag`/`cryptoWithTag`/`hasCrypto` `key_continuity.go:216,228,330`, `sdesInline` `rtptransport.go:286`, `sdesKey` regexp `media_exchange.go:378`, `sdesLifetime` regexp `rtptransport.go:349`, `checkCryptoLine` `pkg/assert/sdp.go:146`, `applySDP` crypto branch `diago.go:5762` | `sdp.Crypto{Tag, Suite, Inline, Lifetime, MKI}` parse and format. Phase 2: `Crypto{Tag, Suite, Key, Lifetime, MKI, Params}`, `Cryptos`, `Section.EditCryptos`; `checkCryptoLine` keeps its raw-token RFC 4568 check over `Suites` |
| Direction, four copies: `directionAttr`/`sdpDirection` `key_continuity.go:32-57`, `directionIsHeld` `diago.go:3301`, `sdpDirection` `pkg/assert/sdp.go:200`, `applySDP` direction strip `diago.go:5755-5759` | `sdp.Direction(body)`, `sdp.SetDirection`. Phase 2: `Direction` and `Section.SetDirection`; `directionIsHeld` is `Direction != sendrecv` |
| `;`-parameter scanning: `parseEventHeader` `diago.go:3438`, `parseSubscriptionStateHeader` `:3464`, `DecodeIdentityHeader` `pkg/stirshaken/identity.go:76-97` | One parameter splitter. Phase 3: `headerParams` serves the two endpoint parsers; `DecodeIdentityHeader` keeps its own loop, which rejects a parameter without `=` and strips `<>` |
| Tag extraction `h.Params.Get("tag")` with nil guard, 16 sites: `session.go:131,151,154`, `diago.go:1598,2694,3326,3333,3768,3773,3821,4214,4722,4861,4865,5513`, `refresh.go:151,154` | `tagOf(h)`. Phase 3: done, over a From or To header |
| Manual CSeq reads beside the existing `cseqNo`: `diago.go:2349,2537,2765,3743,4077,4217,4280` | `cseqNo`. Phase 3: done; `cseqMethodFromResponse` covers the two method reads |
| Non-blocking channel send with a dropped-message log, five copies: `diago.go:264,1457,1490,1507,1539` | `offer(ch, msg)`. Phase 3: named `trySend`, as `offer` is SDP vocabulary in the package |
| Headers-and-body extraction for req/res pairs: `diago.go:5349-5354` and `:5459-5464` | `headersAndBody(sip.Message)`. Phase 3: `headersAndBody(req, res)`, since callers hold the pair |
| Contact header literal: `diago.go:2113,4039,4090` | `d.contact()`. Phase 3: done |
| Allow + Supported pair: `diago.go:2297-2304,4108-4115` | `d.capabilityHeaders(msg)`. Phase 3: done |
| Outbound `LoggedMessage` literals beside `inboundLog`: `diago.go:2394,2459,2904,2934,4185,4484` | `outboundLog`. Phase 3: five of six; the 200 to CANCEL that sipgo sends has no message to log from |
| Transport normalization: `diago.go:1040` (lower, ""→udp), `:1849` (EqualFold and != ""), `:2159` (upper, ""→UDP), `isWebSocket` `:434`, `pinTransport` `:6339`, `isUDPTransport` `capture.go:149` | `d.transport` set once in `Start`. Phase 3: a `transport()` method, so an endpoint built without `Start` (unit tests, setup-resolved transports) reads the same normalization |
| `applyStepPayload` closure trio for request and response: `diago.go:2307-2316` vs `:4118-4127` | Take `sip.Message`. Phase 3: done, with `RemoveHeader` |
| `callIDMatchesStepDialog` / `requestCallIDMatchesStepDialog` `diago.go:4928,4957` identical bodies | One, over `msgCallID`. Phase 3: `stepDialogAccepts` |
| `matchMsg` method-match blocks `diago.go:4876-4891`: the same condition twice after `methodMatches` at `:4849` | One block. Phase 3: done |
| `captureRTP` / `captureRTCP` `capture.go:164-218` differ in port offset and marshal; `rtcpDispatcher.onRead`/`onWrite` `:279-302` | One each. Phase 3: `captureMedia` and `rtcpDispatcher.dispatch` |
| Packet deep copy in `ObservingRTPSession.ReadRTP`/`WriteRTP` `rtp_observer.go:54-57,79-82` | Helper. Phase 3: pion's `Packet.Clone` |
| `prackRequestRole` vs `inviteOrPrackResponseRole` `diago_sdp.go:317,422`: differ in the mismatched-quadrant value | One with a parameter. Phase 3: `answerRole`, behind the two named one-line wrappers the decision table reads |
| `forkRootSeed` literal `pkg/dialog/manager.go:319-336` vs `:361-378` | `seedFrom(p)`. Phase 5: done |
| `pkg/generate/pool.go:61-75` vs `:76-90` | One helper. Phase 5: `source(cfg, side)` |
| `report.TimeSample` literal `pkg/runner/benchmark.go:161-172` vs `:246-257` | Define `snap` before the sampler. Phase 5: done |
| `validate.Error{Line: lineHint, Rule, Message: fmt.Sprintf("step %d: ...")}` 60 literals; five maps built from `td.Participants` (`buildParticipantSet`, `buildTransportMap`, `participantType`, `byName`, `controlled` x3) | `stepErr(i, rule, format, args...)`; one `byName`. Phase 4: `stepErr(i, line, rule, format, args...)` at all 46 step errors, so the four that carried no line hint now carry the step's; one `participants` index with `known`, `controlled` and `transport` |
| `assert.Result{Rule: rule, Passed: false, Error: ...}` 50 literals across `pkg/assert` | `pass(rule, actual)` / `fail(rule, actual, err)`; `EvaluateTLS` and `EvaluateIdentity` already have a local `fail`. Phase 4: done, 131 literals; a result whose verdict is computed (`Passed: ok`) stays a literal |
| `Runner.Run` append-and-fail block repeated 7 times `pkg/runner/runner.go:321-330,340-348,383-391,396-403,407-415,446-450,468-471`; `StepResult` literals 15 times across `executeSend/Response/Expect/Media` | `record(ar)` closure; `stepFail(err)` builder. Phase 5: `record` inside the step loop at the five assertion sites; `stepFail(step, start, err)` and `stepPass(step, start)` at the nine results that were one or the other; the three skipped results stay literals |
| `run.go` benchmark branch vs functional branch: setup lookup and call `:240-258` vs `:435-453`, addrMap `:268-276` vs `:511-519`, host overrides `:279-287` vs `:545-551`, teardown | `runSetup`, `addrMap`, `hostOverrides`; `runBenchmark` / `runFunctional` |
| Two result type sets: `runner.{Result, StepResult, AssertResult, Refresh}` and `report.{FunctionalResult, StepResult, AssertionResult, Refresh, MediaResult}`, bridged by `convertResult` `run.go:677-756` | Runner emits `report.FunctionalResult` (runner already imports report); delete `convertResult` |
| Media check names in four places: `EvaluateCheck` switch `pkg/media/evaluate.go:16-223`, `ReadsRTP` `:449`, `IsCrossLegCheck` `:459`, `validMediaChecks` `pkg/validate/validate.go:54-68` | `var checks = map[string]check{eval, readsRTP, crossLeg}` in `pkg/media`; validate reads its keys. Phase 7: done (`KnownCheck`, `Checks`) |
| `OneLine` and `escapeCell` truncation `pkg/report/run.go:405-418`, `benchmark.go:21-31` | One. Phase 5: `truncate` under both |
| Comma-list tag split: `ParseTags` `run.go:931-944` vs `applyConfigAttrs` `parser.go:483-490` | One helper on `strings.FieldsFunc`. Phase 4: `parser.ParseTags`, which the root `ParseTags` wraps |

### C. Oversized functions

Splits move code; no logic changes. Line ranges name the blocks.

| Function | Size | Split into |
|---|---|---|
| `Diago.Start` `pkg/endpoint/diago.go:944` | 887 lines, cyclo 134 | `tlsConfigs(cfg)`, `newUA`; the `blockingHandler` closure `:1144-1573` as `handleRequest(ctx, req, tx)`; its per-method switch `:1302-1425` as `fireOnRequest(ds, req)` beside `fireOnSent`/`fireOnReceived`; `tx.OnCancel` body `:1477-1512` as `onCancel`; the ACK drain `:1522-1557` as `drainFailureAcks`; `OnAck` closure `:1582-1696` as `handleAck`; listener startup `:1709-1794` as `listen`. Phase 6: as listed plus `newClient(host, transport, poolAddr)`; `listen` returns the pool address; `fireOnRequest(c, ds, req, laterOverlap)` is a `Diago` method (its INVITE arm verifies STIR and resets the fork group) and reads `hasToTag(req)` where the handler's `reinvite` stood; `onCancel(c, ds, cancelReq)`, `drainFailureAcks(ctx, tx, done)`, `handleAck(req, tx)` |
| `Diago.sendRequestOn` `:1841` | 1,042 lines, cyclo 244 | `buildRequest(c, ds, step)` `:1864-2173`; `attachOffer` `:2193-2272`; `sendACK` `:2392-2455`; the `tx.Responses` drain `:2573-2610`; `handle` closure `:2660-2812` as `onResponse(c, ds, req, res, ...)`; observer loop `:2817-2863` as `drainObserver`. Phase 6: `sendOp` holds the former locals; `buildRequest`, `attachOffer`, `finishRequest` (RAck, capability headers, payload, credentials, offer state, STIR, host override), `sendACK`, `startTransaction`, `openGate`, `drainResponses`, `drainObserver`, `onResponse`, `drainBuffered`. The three defers (an ACK's exchange drop, `endOffer` without a transaction, the fork offer's drop) run in `cleanup`, deferred where the first was; `reinviteSent` and `txStarted` were one flag |
| `Diago.respondTo` `:3867` | 591 lines, cyclo 164 | `branchTag` `:3882-3900`; `responseSDP` `:3913-4002`; `buildResponse` with reliable headers `:4014-4115`; `transitionOffer` `:4134-4174`; `publishAckRouting` `:4200-4259`; `settleExchange` `:4350-4362`; `fireOnResponseSent` `:4366-4417`. `reliableProvisionalAllowed` is evaluated twice (`:3942`, `:4070`); `firedAnswerSent` is written and discarded (`:4202,4250,4394`). Phase 6: `respondOp` with those methods plus `recordSent`, `beforeRespond` and `release`; `reliable` is computed once in `branchTag`; the blocks' inline comments became the methods' docs |
| `Diago.matchMsg` `:4655` | 248 lines, gocognit 96 | `matchResponse`, `matchRequest`. Phase 6: done; `matchMsg` dispatches on the step kind |
| `Run` `run.go:122` | 513 lines, cyclo 99 | `runSetup`, `runBenchmark` `:236-430`, `runFunctional` `:432-628`; `defer closeCaptureWriters()` leaves the loop. Phase 7: done, plus `addressMap` and `hostOverrides` shared by both paths; `runSetup` also resolves the participants and re-validates them; the capture writers now close after teardown instead of before |
| `Runner.executeMedia` `pkg/runner/runner.go:864` | 433 lines, cyclo 94 | `awaitMedia` `:883-906`, `startEcho` `:917-936`, `planRecordings` `:962-1027`, `startRecordings` `:1046-1060`, `playAll` `:1082-1186`, `stopAndVerify` `:1208-1290`. Recording path `/tmp/sipmaid-recording-...` `:1047` becomes `os.CreateTemp`. Phase 7: on a `mediaOp` holding the echo readers and recorders, plus `discardRecordings` and `play` (one playback goroutine); the recording file is `os.CreateTemp` in the temp dir with the step index and participant in its name |
| `Runner.Run` `:149` | 330 lines, cyclo 74 | `evaluateStepAssertions` `:264-332`, `evaluateMediaAssertions` `:335-420`, `finish` `:423-472`. Phase 7: done; the step evaluator returns the copies checks for `finish` |
| `validate.checkSteps` `pkg/validate/validate.go:543` | 312 lines, cyclo 106 | `checkMediaAssertions` `:591-703`, `checkTracked` `:641-669` (also replaces `checkTrackedWebRTC` `:887-910`, which repeats `:660-661`), `checkStepAssertions` `:706-722,765-780,830-850`, `checkSDPModes` `:730-756`, `checkDUTOutbound` `:783-805`, `checkRetransmit` `:809-829`. Phase 7: done; `checkStepAssertions` walks a step's rules once, so a step's TLS and copies errors now come before its dialog-ref ones; `checkTrackedResolved` runs `checkTracked` from `Participants` after setup |
| `parser.parseBlock` `pkg/parser/parser.go:81` | 256 lines | Post-step annotations `cseq`/`branch`/`reliable`/`retransmit`/`allow_illegal` `:141-208` share one shape (needs a step above, sets a field): table. Phase 7: `postStepAttrs` and `beforeAnyStep`, one warning text (`@key "value" before any step; ignored`, the value when there is one) |
| `parser.applyStepAttrs` `:727`, `applyConfigAttrs` `:476`, `applyParticipantAttr` `:605` | 148, 126, 89 lines | Key-to-setter maps. Phase 7: `stepAttrs`, `configAttrs`, `participantAttrs`; `media.playCount` now creates the media config like its siblings instead of dereferencing a nil one |
| `BenchmarkRunner.Run` `pkg/runner/benchmark.go:54` | 225 lines | `sampler`, `dispatch`, `drain`. Phase 7: methods on a `benchRun` holding the limiter, semaphore and counters; the plain `dispatched` and its atomic mirror are one counter |
| `media.EvaluateCheck` `pkg/media/evaluate.go:16` | 208 lines | Table (see B). Phase 7: `checks` with `Checks()`, `KnownCheck`, `ReadsRTP` and `IsCrossLegCheck` reading it |
| `dialog.State` `pkg/dialog/state.go` | 35 five-line lock-wrapped getter/setter pairs; identity fields also exported "for tests" | Unexport the fields; group the offer/answer latches (`offer`, `offerSnapshot*`, `inviteOACompleted`, `delayedOfferOut`, `offerIn2xx`) into one struct behind two methods. Phase 9: the identity and FSM fields are unexported (`Name`, `ForkParent` and `BranchTag` stay, set once at creation); the latches are `offerAnswer` in `offer.go` with pure `snapshotFor`, `settle` and `takeOfferIn2xx`; the accessors are one-liners over `read`, `update` and `modify` (the two lock helpers plus one returning a value), except the three multi-value getters, which keep an explicit lock; the public API is unchanged, external tests read through `Identity()`, and nothing outside sipmaid imports `pkg/dialog` |

### D. Comments

Cut:

- Review-trail text: `codex vN BLOCKER/HIGH/MEDIUM/LOW`, `Cluster N`, `cluster-N vN MK`, `Round N`, `B4`/`B6`, `F1`/`F2`/`F3`, `M1`..`M10`, "(codex round 4, BLOCKER 1)". 226 lines in 22 files. The decision they record lives in `docs/specs`.
- Stale pointers: `diago v0.28.0 ... rtp_session.go:527-569` (`pkg/media/evaluate.go:240-248`, `collector.go:365-369`, `rtp_observer.go:24-28,66-75`, `capture.go:30`) while go.mod pins v0.32.2; sipgo and diago source line numbers (`diago.go:1123,1752,1766,2558,2839,5255,6307,6335`, `webrtc.go:77`, `comfort_noise.go:38`). Keep the file name and the behavior; drop the line numbers.
- Comments restating the next line: `// Create UserAgent`, `// Call-ID`, `// Max-Forwards`, `// Content-Length`, `// Via header`, `// Add direction.`
- Design essays duplicated in `docs/specs`: `capture.go:1-46` package doc, `comfort_noise.go:17-46`, `media/dtmf.go:28-63`, `Stop()` `diago.go:5238-5260`, `certCache` `:5955-5972`, `forkRootSeed` `manager.go:53-99`, `SDPRoleFor` table notes `diago_sdp.go:77-115`.
- Dead rationale: `containsString` "pre-1.21 builds" `:3703`; `uint32ToDecStr` "test-file duplicate" `:3600`; "FSM event wiring is UAC-side only ... future workstream" `:3027-3032` (UAS events exist); `PhaseTerminating` "external callers" `state.go:64-67`.

Keep: an RFC citation next to the rule it justifies; a sipgo or diago behavior
that forces a workaround (`pool.Add` race `:1750-1758`, unbuffered
`ClientTx.responses` `:2550-2560`, `tx.Acks()` `:1470-1475`, wss pool key
`:6352-6362`, `ws.DefaultDialer` copy `:6305-6310`); lock-order notes; the
`matchMsgLocked` unlock note `:5006-5013`.

### E. Timing

Production sleeps and polls:

| Site | Now | Proposal |
|---|---|---|
| `pkg/runner/runner.go:1548` `waitForSubscriptionTermination` | 10 ms poll | `dialog.State.WaitForCondition` (exists, `state.go:1094`). Done 2026-10-20 (phase 12): `WaitForCondition` on `!HasOpenSubscription`, the ceiling (`referNotifyWait`) as a ctx timeout |
| `runner.go:855` `waitUasEchoResponse` | 100 ms poll, `println` to stdout `:850-851` | Stays a poll (RTP stats have no signal) with the immediate first check it has today (`:831`); interval named, prints dropped. `retryUntil` (`:2165`) does not fit: its first check waits a tick. Done 2026-10-20 (phase 12): a ticker at `echoPoll`, the ctx-first check and its errors kept, prints dropped |
| `runner.go:460` | 100 ms "late messages" before the audit | Named constant; Decision D5 for a signal. Done 2026-10-20 (phase 12): `Runner.awaitQuiet` waits until `auditQuiet` (100 ms) has passed since the latest `Endpoint.LastMessage`, a message logged meanwhile restarting the window, `auditQuietCeiling` (3 s) at most; zero wait when the logs have been quiet that long already. The wait outlasts the old 100 ms only while SIP messages keep arriving within 100 ms of one another after the scenario, when the old sleep audited mid-burst. Codex argued both ways: one pass wanted the old 100 ms as the cap, the next showed that such a cap cuts the window short after a late message, as the old sleep did; the window keeps its restart, per D5. A message logged between the last quiet check and the audit's read of the logs is audited if it lands before its endpoint's log is read and is otherwise later than the audit, as with any window (raised by Codex, kept). The stamp is per call and covers both directions (`call.logMessage` appends and stamps): a stamp on the shared socket would hold a benchmark call while other calls keep the socket busy, and an inbound-only stamp would miss a reaction to the scenario's last send |
| `runner.go:1206` | 200 ms "last RTP packets" after a media step | Same. Done 2026-10-20 (phase 12): a step that judges its media, by assertions or a recording to verify, keeps the 200 ms as `mediaTail`, a collection window: its collectors and audio verify judge what lands in it, and RTCP (every 5 s from diago), comfort noise (every 100 ms from sipmaid, on its own SSRC) and late RTP have no end signal. A step that judges nothing skips it. A first version ended every step once an RTP read count kept on the call's RTP path was flat for 40 ms; over four passes Codex showed RTCP, comfort-noise, SSRC, continuity and audio-verify verdicts depend on the tail. Replacing it with a stop on the step's own traffic is queued in G |
| `runner.go:1526` | 500 ms after cleanup BYEs | Same. Done 2026-10-20 (phase 12): cleanup waits for each BYE's final response, matched by the BYE's branch, CSeq and method (`Endpoint.AwaitFinal`; the call notes the identity each final carries, its top Via branch, CSeq number and method, in the same locked step as its log entry, on the observer and CANCEL response paths: a CANCEL is told from its INVITE, a malformed final with another CSeq ends no wait, and the audit never runs ahead of the logged final. A final the observer drops on a full channel is never logged and runs out the ceiling, as the old sleep did; a note on the transaction path woke cleanup before the log append, Codex), `byeFinalCeiling` (500 ms, the old sleep) at most for all of them. Any final ends the wait, whatever the dialog's phase. A first version waited for the dialog to leave `PhaseEnding`, which a non-2xx final never causes and a BYE sent mid re-INVITE never enters (Codex; see G). A peer that never answers (sipmaid's own UAS answers no BYE a step does not expect) runs out the ceiling, so a failed run's cleanup takes no longer than before. A cleanup BYE in a passed run fails the audit whatever its final, so the wait changes no verdict |
| `pkg/endpoint/call.go:488` | `copySettle` 500 ms (T1) after `@retransmit` | Keep; already named and justified |
| `pkg/endpoint/media.go:73` | `fmt.Printf` to stdout from library code | Remove. Done 2026-10-20 (phase 12), with the two counters that fed it |

Tests: 37 `time.Sleep` (`diago_integration_test.go` 8, `diago_cn_test.go` 8,
`diago_dtmf_test.go` 7, `diago_fsm_expansion_test.go` 4, `diago_capture_test.go` 4,
`diago_fork_test.go` 2, `webrtc/demux_test.go` 2, `media/collector_test.go` 1,
`sticky_sdp_integration_test.go` 1). Each waits for an ACK, a phase, or RTP to
arm: `State.WaitForPhase`/`WaitForCondition`, `require.Eventually` on
`RTPReady`, or a collector count.

### F. Tests

- Duplication: 83 `dupl` blocks. `pkg/validate/validate_test.go` (21) repeat
  `td := &types.TestDefinition{...}; errs := Validate(td); for ... e.Rule ==`;
  `pkg/runner/runner_test.go` (21) repeat a media `TestDefinition` literal;
  `pkg/assert/tls_test.go` (11), `capture_unit_test.go` (6),
  `media/evaluate_test.go` (5), `collector_test.go` (4). Table-driven tests with
  `hasRule(errs, rule)` and a `mediaTD(...)` builder.
- Harness: `pkg/endpoint` tests carry 30 one-off helpers (`setupUACUASPair`,
  `sdesPair`, `webrtcPair`, `mediaPairWith`, `reInvite`, `refreshFrom`, ...).
  One `pair_test.go` fixture with options (transport, SRTP, media, codec) that
  returns both endpoints and a cleanup.
- Coverage holes to close before the phase that touches them: `session.go`
  (0%: the benchmark path runs only against a DUT) gets a loopback test that
  runs `BenchmarkRunner` over two shared `Diago` endpoints at 2 CPS for 5
  calls; `applyCredentials` (9.5%) and `loadSTIRConfig` (8.7%) are covered by
  integration tests, so measure with `-tags integration` before adding tests.
- Corpus check: a test (env `SIPMAID_CORPUS`, skipped when unset) parses and
  validates every `.md` and `.md.pending` under PEE `e2e/sip`, so parser, validate and types
  changes are checked against the 189 real scenarios, not only the 78 local
  ones; a file with no `sequenceDiagram` (a generated report, a README) is
  skipped. It fails on a parse or validate error and prints `td.Warnings`. The
  command goes in the AGENTS.md Test section (there is no root justfile).
- Message-sequence golden: for every scenario `TestScenarios` runs, each
  endpoint's `MessageLog` reduced to direction, method or status code, CSeq
  and a normalized header set (Call-ID, tags, branches, ports, SDP `o=` and
  `c=`, dates replaced by placeholders) is compared with a checked-in file
  under `tests/golden/`; a `-update` flag rewrites them. A wrong move in the
  phase 6 and 7 splits shows up as a diff instead of a DUT flake.
- Existing nets, unchanged: `TestScenarios` (root) runs every DUT-free
  `tests/*.md` through `Run`; the compose DUT runs 40 scenarios; integration
  tests cover the endpoint on loopback.
- Mixed assertion style (87 files testify, 57 plain `testing`): leave.

### G. Found by the phase 0 tests

- The SDP copies disagree, so the phase 2 helpers cannot keep every copy's
  behavior. `pkg/sdp/sdptest` holds 71 bodies; each package pins its copies
  in `testdata/sdp`. Readers: the endpoint direction reader takes the audio
  section's first direction line, the assert reader the last;
  `directionIsHeld` trims spaces, the others read `a=sendonly ` as no
  direction; `rtpmapTypes` keeps a clockless `a=rtpmap` and drops an unlisted
  payload type, `PayloadClocks` the opposite; `audioCodecs` and
  `telephoneEventPT` accept unlisted types; the assert codec check is
  case-sensitive and scans every section, video and declined audio included;
  `cryptoTag` and `cryptoWithTag` scan the whole body; the assert format
  check rejects diago's `AES_CM_256` spelling that `sdesInline` and
  `srtpSuites` accept; `crypto present` accepts a line with no key params;
  `originLine` accepts non-numeric ids, `originID` rejects them and returns
  the maximum with `ok=false` on overflow; the media and endpoint readers
  pick a declined (port 0) first audio section. Rewriters: `stampOrigin` and
  `setCN` re-emit CRLF and drop blank lines; `advertiseSDPOrigin` keeps bytes
  but collapses the `o=` line's spacing; `applySDP` splits on CRLF only (an
  LF body gets the direction line before `v=0` and keeps its old one, a mixed
  body is truncated by the codec filter), strips direction from every section
  and appends the new one to the last section, and its codec filter drops
  other sections' `a=rtpmap` lines and empties a second audio section;
  `setCN` adds CN to a declined first audio section; `sdesKeysForDiago` turns
  `inline:KEY|1:4` into `inline:KEY:4`. Decision D7.
- Found by the phase 2 review: an answer to an offer whose audio section is
  declined (`m=audio 0`) renders live audio (`buildLocalSDPFor`), where RFC
  3264 §6 wants port 0 back. Not reachable from any scenario; phase 7 answers
  a declined audio section with port 0.
- Seen during the phase 3 DUT runs (2026-10-19), twice in six full runs
  and never in eight runs of the two scenarios alone: the second scenario,
  `dut-advertise-wildcard-bind`, failed to start with `listen udp
  0.0.0.0:15060: bind: address already in use` right after
  `dut-ack-sdp-stripped` released 127.0.0.1:15060. `Stop` waits for the
  listener goroutine and a start/stop probe (`TestStopReleasesListener`)
  never finds the port held, so the holder is unknown. In one `go test
  -race ./...` run of the phase 4 tree three media goldens (`media-echo`,
  `media-early-preview`, `media-early-preview-delayed`) captured no sent
  message at all and passed alone and in two reruns. `Start` also waits
  its full 5 s after the listener has already failed; phase 7 fails fast on
  `listenDone` with the listener's error, so the next occurrence names it.
- A data race: `run.go` calls `SetTargetResolver`, `SetHostOverrides` and
  `OnNewCall` after `Start` (`run.go:308-336`, `:528-553`) and the request
  handler reads the fields with no lock (`diago.go:1162`); `-race` flags it
  when a request arrives early. Phase 7 sets them before `Start`, as
  `benchmark_loopback_test.go` does.
- Receive order in an endpoint's log is not stable: a peer's back-to-back ACK
  and BYE reach separate handler goroutines. The golden sorts received start
  lines; nothing else depends on the order.
- Tests write `/tmp/sipmaid-test-*.wav`; phase 7 moves them to `t.TempDir()`
  with the recording path.
- Cause of the intermittents above, found in phase 7 when eight media goldens
  failed in one `-race` run: Codex's `review --uncommitted` runs `go test
  ./...` and `go test -race` in the working tree while the gates run. Two
  `TestScenarios` then share `results/<name>/`, and one reads a pcap the
  other has just truncated: the failed run's leftover pcaps render exactly as
  their goldens. The parallel suites also starve the timing scenarios and
  contend for the fixed ports. The gates now run with no Codex pass in
  flight; the fail-fast `Start` stays, as it names a bind failure either way.
- Seen while splitting `run.go` (phase 7), kept as they were: the benchmark
  path runs no teardown when a shared endpoint fails to start, and leaves
  the started shared endpoints up when the number generator is rejected;
  the functional path tears down on a start failure. Fixing either changes
  a hook call on an error path, so it waits for a decision.
- Coverage: `pkg/endpoint/session.go` 0% to 60.7% from the loopback benchmark
  test; total 83.3% to 83.9%; passing test events 1,663 to 2,911.
- Found by Codex in phase 12, kept as it is: the dialog FSM has no BYE
  transition out of `PhaseUpdating` (`state.go`, the `PhaseUpdating` row
  lists only resumed, held, re-INVITE rejected and transport failure). A
  BYE sent or received while a re-INVITE is pending leaves the dialog in
  `PhaseUpdating`, and the BYE's 2xx then moves it nowhere, so cleanup
  still sees it live (`PhaseUpdating`, or `PhaseAnswered` once the
  re-INVITE is rejected) and sends a second BYE. Nothing in RFC 3261 §15
  holds a BYE back while a re-INVITE is pending. Adding `EventBye` and
  `EventByeReceived` to the `PhaseUpdating` row changes the reported
  transitions and re-INVITE ownership, so it waits for a decision; phase
  12's cleanup no longer reads the phase.
- Found in phase 13's integration run (2026-10-21), kept as it is: under
  CPU load a scripted 100 Trying can leave the UAS after sipgo's server
  transaction already sent its own (RFC 3261 §17.2.1: a 100 within 200 ms
  of an INVITE). The UAC then receives two 100s, the automatic one without
  a To-tag, and the audit counts it as unexpected: `assert-every` failed so
  once, at load 7.5 with other sessions' suites running (the capture shows
  the automatic 100 at 200.8 ms, the scripted one at 263 ms). Marking the
  automatic 100 `Auto` so the audit skips it, or holding it back while a
  scenario scripts the 100, changes what the log records, so it waits for
  a decision.
- Follow-up, its own cycle (2026-10-21; the user: "it sounds crappy"):
  the media pause. Phase 12 keeps `mediaTail`, a fixed 200 ms, on a media
  step that judges its media, and whatever lands in it beyond the step's
  own packets (an RTCP report, comfort noise) changes a verdict only by
  luck. A stop on the step's own traffic (each reader waits for what its
  peer wrote, counted on the call's RTP path) was built on top and dropped
  before commit, as Codex found four ways it ends a step early: (1)
  `rtp_continuous`, `ssrc_constant` and `srtp_secure` read sipmaid's own
  transport, whose socket readers run without a recorder, so a
  recorder-based drain has nothing to wait on; (2) a packet counts as
  read before the recorder writes it, so a scheduling delay drops it from
  the recording; (3) a reader was paired with the step's other party, but
  `@media.play participant=file` and assertion recorders can involve any
  controlled participant; (4) diago writes a packet before returning its
  unknown-codec error, so that write went uncounted. A correct stop counts
  arrivals where each check reads them (the transport when tracked, the
  recording after its write), maps each reader to the participants that
  send to it, and counts every packet put on the wire.
- Found by Codex in the test-plans spec review (2026-10-21), kept as it is:
  a capture directory that cannot be created (`run.go:587`, a path held by a
  file such as another scenario's or a plan's report) disables capture for
  that scenario without failing it, so a scenario that asserts on its PCAP
  sees a missing capture, not the collision. Report and capture paths come
  from free-text `@name`s, so two scenarios can also collide with each other.
  A name holding `/` (`plans/p`) writes no markdown report at all: only
  `results/` is created (`run.go`), so the write fails silently.
- Found by Codex in test-plans phase 3 (2026-10-21), kept as it is: a
  cancelled run still calls the next scenario's `@setup.run` (the run loop in
  `run.go` checks no context between files), so a hook that does not honour
  its context provisions after the run stopped. Plans guard their setup on
  the context; plain scenarios keep today's behaviour until decided.
- Seen in test-plans phase 4's gate (2026-10-21), not yet fixed:
  `TestStopReleasesListener` failed once under a full `go test -race ./...`
  (iteration 22: `listen udp 0.0.0.0:23292: bind: address already in use`
  after both endpoints' `Stop` returned), preceded by sipgo's `UDP ref went
  negative on try close`. It passed 20 runs alone and 3 runs of the package.
  `Stop` can return before the UDP listener is released when the host is
  loaded; the sipgo connection ref count is the lead.
- Seen in the same gate (2026-10-21, load average 18-20 from another
  session's build), not yet fixed: `TestScenarios/media-echo` step 4 failed at
  2.52 s with `[echo-test] error "UAC": [echo-test]: parent context was
  canceled`, its assertions passing. It passed 5 runs alone and 5 with
  `-race`. The echo step's end can surface the cancel that stops its readers
  as the step's error; a `review-echo-mode-fix` branch elsewhere touches echo
  mode, so check it there first.

## Phases

One commit each, reviewable on its own. Gates in Constraints. Phases 2 to 12
also run the compose DUT. Phases touching parser, validate or types also run
the corpus check.

0. Test scaffolding (F): corpus check, `pair_test.go` fixture, table-driven
   validate/runner/tls tests, test sleeps to waits, benchmark loopback test;
   table tests for the phase 2 `pkg/sdp` helpers against the inputs the
   copies handle today (CRLF and LF, blank and trailing lines, mixed-case
   codec names, `a=rtpmap` without channels, static payload types with no
   `a=rtpmap` (`codec.go:84`), session-level versus media-level direction,
   `a=crypto` with and without lifetime and MKI, several `m=` sections) plus
   the SDP bodies in `tests/`, byte-exact for the rewriters; per-key accepted
   and rejected spellings for every boolean attribute; the result JSON and
   markdown goldens named in D4; the message-sequence golden over the
   DUT-free scenarios. No production change.
1. Mechanical (B first rows, A delete rows): `go fix ./...`, reviewing the 17
   `SplitSeq`/`FieldsSeq` hunks (result ranged once) and the 3 `min`/`max`
   hunks (no float operands); fix `modernize`, `intrange`, `prealloc`,
   `perfsprint`, `errorlint` (`media.go:72,139`), `unconvert`,
   `importShadow`, `octalLiteral`, `sloppyReassign`, `wastedassign`,
   `deferInLoop`; `slices.Sort*`; delete the caller-less Go API
   (`NegotiatedSDP` alias, `Mock.RtpSession`, `SDPRoleFor`,
   `Direction.String`, `RampProfile`, `PhaseTerminating`,
   `EventReferTimeout`); unexport `SetCallID`, `SetRemoteTag`, `Branches`.
   Scenario-visible keys wait for phase 11. Add `.golangci.yml` enabling the
   linters this pass fixed so they stay fixed, with `gocritic` `hugeParam`
   disabled from the start (D3); otherwise phases 1 to 8 fail the lint gate.
2. `pkg/sdp` helpers (B: `Formats`, `Origin`, `Crypto`, `Direction`,
   `SetDirection`, `Has`, `EditAudio`) and the one SRTP suite table; replace
   the call sites listed in B. The phase 0 characterization tables change
   only where D7 says; each changed row is named in the commit message.
   Done 2026-10-19: `Lines` was not needed.
3. Endpoint helpers (B): `tagOf`, `cseqNo` use, `offer`, `headersAndBody`,
   `contact`, `capabilityHeaders`, `outboundLog`, `d.transport`,
   `applyStepPayload(sip.Message)`, one Call-ID matcher, one dialog-identity
   extractor, capture merges, observer copy helper, role helper merge. Done
   2026-10-19.
4. Parser, validate and assert helpers (B): `strictBool`, `splitAttr`, op
   table, annotation table, `stepErr`, `byName`, `pass`/`fail`,
   `inheritDefaults`, one tag-list splitter. Done 2026-10-19.
5. Runner, dialog, generate and report helpers (B): `record`, `stepFail`, one
   substitution engine in `pkg/variables`, `cseqMethod`, `seedFrom`, pool
   helper, benchmark `snap`, report truncation. Done 2026-10-19.
6. Split `Diago.Start`, `sendRequestOn`, `respondTo`, `matchMsg` (C). Moves
   only. Closures that share mutable locals become methods on a
   per-operation struct (`sendOp`, `respondOp`) holding those locals, so
   nothing that was shared becomes a copy. `firedAnswerSent` and the
   duplicate `reliableProvisionalAllowed` call go. Then `diago.go` splits
   into files by concern (start and transport, UAC send, UAS respond, request
   handling, SDP apply); review with `git diff --color-moved`. Done
   2026-10-19: `diago.go` keeps the type, the call registry, the accessors,
   `Stop` and the captures; `diago_start.go`, `diago_send.go`,
   `diago_respond.go`, `diago_receive.go` (handlers, re-INVITE
   classification, expect and match), `diago_body.go` (SDP and multipart
   apply), `diago_media.go`, `diago_stir.go`; the header helpers both sides
   use (`cseqNo`, `partyURI`, `msgCallID`, `contact`, `capabilityHeaders`,
   Allow and Supported values) joined `headers.go`.
7. Split `Runner.Run`, `executeMedia`, `run.go Run`, `validate.checkSteps`,
   parser tables, `BenchmarkRunner.Run`; media check table shared with
   validate (C). `run.go` sets the resolver, host overrides and `OnNewCall`
   before `Start` (G); recording and test audio paths through `os.CreateTemp`
   and `t.TempDir()`; a declined audio section is answered with port 0 (G);
   `Start` fails fast with the listener's error (G). Done 2026-10-19:
   `sdp.DeclinedAudio` and `sdp.DeclineAudio` carry the port-0 answer;
   `listen` returns the listener's error from `listenDone`.
8. Result types (D4): runner emits `report.FunctionalResult`; `convertResult`
   goes. Done 2026-10-20: `Result`, `StepResult`, `AssertResult` and
   `Refresh` merged into `pkg/report`'s types (`Expected` is `Label`, the
   write-only `StepResult.Actual` dropped, `StepResult.Error` an error);
   `FunctionalResult.RecordMedia` builds a media row from a step's recorded
   results, which `Runner.Run` calls per media step, skipped ones included;
   `finish` builds the dialog transitions in declaration order; `Console`
   moved to `pkg/report`. The report goldens are unchanged.
9. `dialog.State` (C last row): fields unexported, latches grouped. Done
   2026-10-20; `state.go` 1362 to 1181 lines, no API change.
10. Single `Endpoint` implementation (D2): `Diago` embeds a `*Session` for
    `currentCall`, set in `NewDiago`; the 80 `d.currentCall` forwarders and
    the duplicate reporter methods go; the nine reporter interfaces fold into
    `Endpoint` (Mock returns zero values). Done 2026-10-20: 34 forwarders
    deleted, `Session.RecordAudio` awaits the media as `Diago`'s did,
    `Session.AutoAnswered` added; `setCurrentCall` is the test seam that
    swaps the call and the embedded `Session` together; `rtpCodecTables`
    falls back to the SDP tables when the endpoint reports no committed
    codecs (nil), which covers the mock as the missing interface did (a live
    Diago session always lists telephone-event, so only a torn-down call
    returns nil, after the runner has evaluated). Codex: `Session.LastReceivedSTIR`
    now returns the copy `Diago`'s did; a mock receiver reports zero copies
    where it used to fail the assertion, per D2.
11. Feature removal per D1 (including `@body` into `StructuredBody`), with
    README and AGENTS.md rows removed, and the unknown-`@`-key warning (D6;
    today `applyStepAttrs` and `applyConfigAttrs` drop unknown keys
    silently). Then the corpus check once more: its warning list for PEE's
    189 scenarios goes to the user (PEE is not edited here). Done
    2026-10-20: the nine keys, `CarrierProfile` with `Reliable100relSet`,
    `Step.CSeqOverride`, `Step.Body`/`BodyType`, `MediaConfig.Threshold`
    (the verify threshold is the 0.7 constant), `RampConfig`,
    `DurationRange` and `MediaDefaults.SampleRate` are gone; `@body VALUE`
    sets `StructuredBody.Content` (so beside `@body.type` it now carries
    that Content-Type, and beside `@body.content` the later one wins; no
    scenario combines them). The warnings name the case: an unknown key, a
    test-level key that lands on a step (one between participant lines or
    after the last step still applies as config), a step key with no step
    below, a `%%`-only key such as `@dialog` in Note form, an unknown `k=`
    on a participant. The corpus check found zero warnings in PEE's
    scenarios, sipmaid's `tests/` and `e2e/tests/`.
12. Timing (E, D5): the subscription poll to `WaitForCondition`; the echo
    poll kept with its prints dropped; the three settle sleeps replaced by
    signals (BYE finals, a flat receive count, an idle inbound window), as
    the D5 block says. Its own commit, last in the cycle before 13. Done
    2026-10-20 for the audit (an idle window per call, `awaitQuiet`) and
    the cleanup (each BYE's final, `Endpoint.AwaitFinal`); no signal fits
    the media tail, which stays as `mediaTail` on a step that judges its
    media and goes from one that does not, open in D5. `pkg/runner/wait.go`
    holds the bounds; `Endpoint.LastMessage` and `Endpoint.AwaitFinal` are
    the new interface methods. The production `time.Sleep`s left are
    `copySettle` (T1 from the last `@retransmit` copy), kept per the row
    above, and `mediaTail`, kept on steps that judge their media; a stop on
    the step's own traffic is a queued follow-up (G, D5).
13. Comment sweep (D), README line 166 changed to `@body.sipfrag 100 Trying`,
    README/AGENTS.md refresh; AGENTS.md notes gain the `pkg/sdp` rule ("SDP
    is parsed through `pkg/sdp`, never by splitting lines in place").

## Verification

- Phases 0 to 13: `go vet ./...`, `golangci-lint run`, `go test -race ./...`,
  `go test -tags integration ./... -race`.
- Phases 2 to 12: `just -f e2e/justfile test` alone, all 40 passing.
- Phases 1, 4, 7, 11: `SIPMAID_CORPUS=~/.local/dev/pee/e2e/sip go test ./ -run TestCorpus`.
- Phase 12: the compose DUT three times in a row; `tests/` timing scenarios
  (`rtp_continuous`, `onset`) three times in a row.
- After phase 13: the Baseline table re-measured and appended to this file.

## Decisions

<<<<<<< feature-removal
||| claude [recommend] Remove, no replacement: `carrier_profile`/`profile` with the `Reliable100relSet` machinery, `@media.sample_rate` (never read), `@cseq`, `@body_type` (parsed, never read). Zero scenarios in sipmaid or PEE use them, none is in the README, and PEE's Go code references none of the types.
||| claude [recommend] Keep `@body.sipfrag`: it is the only way to send a `message/sipfrag` NOTIFY with the right Content-Type, and the README transfer section documents that body under the wrong key (phase 13 fixes the example).
||| claude [recommend] Decide: `@ramp` (`RampUp`, the limiter ramp goroutine), `@call.duration` (`DurationRange`), `@media.threshold`, `@media.direction`, `@media.duration`. Zero scenarios use them; the README documents `@ramp` (line 551). Removing all five deletes about 200 lines across parser, types, runner and report. Keeping them costs nothing at run time.
||| claude [recommend] Fold `@body VALUE` into `StructuredBody.Content` so one body model remains. Two validation rules then also see a raw body: `dut_outbound_body` (`validate.go:791`, a body on a DUT-originated step) and `body_part_exclusive` (`:979`, `@body` beside `@body.part`). Both describe a scenario that cannot work today; zero scenarios hit them.
||| user [accept] 2026-10-20. "lets go": all three groups as recommended.
=======
Decided: remove `carrier_profile`/`profile` with `Reliable100relSet`, `@media.sample_rate`, `@cseq`, `@body_type`, `@ramp`, `@call.duration`, `@media.threshold`, `@media.direction`, `@media.duration`; fold `@body` into `StructuredBody.Content`; keep `@body.sipfrag`. Phase 11, after the corpus check confirms zero users again.
>>>>>>> feature-removal

<<<<<<< single-endpoint-implementation
||| claude [recommend] `Session` becomes the only `Endpoint` implementation. `Diago` keeps `Start`, `Stop`, the transport and the call registry; its `Endpoint` methods delegate to `Session{d, d.currentCall}`. Removes the 80 `d.currentCall` forwarders and the duplicate reporter methods; `session.go` gains coverage from every functional test. Mechanism: `NewDiago` creates `currentCall` (`diago.go:856`) and the pointer is never reassigned, so `NewDiago` also sets an embedded `*Session{d, currentCall}`; the forwarders become promoted methods, `Session.Send`/`Expect` already route per call (`session.go:204-213`), and the pre-`Start` setters (`SetCapture`, `run.go:490`) keep working. Alternative: the runner opens a `Session` itself for the functional path, which also removes `currentCall` from the receive path; larger, same end state.
||| user [accept] 2026-10-20. "i prefer one implementation rather than 2".
=======
Decided: `Session` is the one implementation, embedded in `Diago`; the forwarders and the reporter interfaces go; phase 10.
>>>>>>> single-endpoint-implementation

<<<<<<< step-by-value
||| claude [recommend] Keep `types.Step` (296 bytes) and `AssertRule` (80 bytes) passed by value and disable `gocritic` `hugeParam`. Value semantics are what let `resolveStep` return a modified copy; the copies are off the hot path.
||| user [accept] 2026-10-20.
=======
Decided: by value, `hugeParam` stays off.
>>>>>>> step-by-value

<<<<<<< result-types
||| claude [recommend] Move `Result`, `StepResult`, `AssertResult`, `Refresh` from `pkg/runner` into `pkg/report` (runner already depends on report) and delete `convertResult`. The runner builds `report.MediaResult` where it records a media step (it holds the step, its participants and `AudioScore`, which `convertResult` reads from `td` at `run.go:714-719`) and sets the SRTP, codec, bidirectional and SSRC flags from that step's assertion results. Phase 0 pins the JSON and markdown for a media step without assertions, a failed assertion, an audio score, dialog transitions and a refresh before the move.
||| user [accept] 2026-10-20.
=======
Decided: the result types move into `pkg/report` and `convertResult` goes, as recommended; phase 8.
>>>>>>> result-types

<<<<<<< settle-sleeps
||| claude [recommend] Phase 8 names the three settle sleeps (`auditSettle`, `mediaTail`, `byeSettle`) and leaves their values. A signal-based replacement (no inbound message for N ms before the audit; the BYE's 200 observed before the audit) changes run timing and needs the DUT suite and the PEE suite to agree; propose it as its own cycle after this one.
||| user [reject] 2026-10-20. "i dont want any sleeps going on": replace them, in phase 12 of this cycle.
||| claude [edit] Phase 12 replaces the three: the cleanup waits for each BYE's final response (or the dialog's terminated phase) bounded by the cleanup timeout; a media step's collectors stop once the receive count has been flat for a packet interval or two, the current 200 ms as the ceiling; the audit runs once every endpoint's inbound channel has been idle for a quiet window measured from the last arrival (it cannot be zero, or a late unexpected message passes). Its own commit after every behavior-neutral phase, so a timing regression in PEE's suite bisects to one commit; PEE's 189 scenarios rerun on the module bump.
||| claude [gap] 2026-10-20, found in phase 12 review. No signal can end the media tail without changing what is judged in it. A media step's collectors and audio verify judge everything landing in the 200 ms after the media stops, and RTCP (every 5 s), comfort noise (every 100 ms, its own SSRC), late RTP and DUT-injected traffic have no end signal, so an early stop changes what `rtcp_*`, `srtcp_present`, `srtp_secure`, `cn_*`, `ssrc_*`, `rtp_continuous` and the audio match see. (a) A step that judges its media (assertions or audio verify) keeps the 200 ms as a collection window, and a step that judges nothing skips it: no verdict changes, one fixed window stays. (b) Every step ends once its RTP read count has been flat for 40 ms, as decided: faster, and those verdicts can differ on calls with RTCP, comfort noise or jitter. The tree holds (a); recommend (a).
||| user [accept] 2026-10-21. "if its the same you can commit phase 12 and do this on top": phase 12 commits with (a); a follow-up commit replaces `mediaTail` with a stop on the traffic itself, once the receiver has read every packet its peer sent, else once no packet has arrived for 40 ms, 200 ms at most. Stopping is the more correct measure: a step is judged on its own media and the packets still in flight, and what the pause caught beyond them (an RTCP report, comfort noise) it caught by luck.
||| user [accept] 2026-10-21. "just drop it but we need a follow-up because it sounds crappy and as you said \"lucky\"": the traffic-based stop, built on top of phase 12, is dropped before commit after Codex found four ways it ends a step early; `mediaTail` stays on steps that judge their media, and replacing it is queued in G as its own follow-up.
=======
Decided: no fixed sleeps where a signal exists. Phase 12 replaces the audit and cleanup sleeps with signals and converts the polls; the media pause stays only on steps that judge their media, and a stop on the step's own traffic is a queued follow-up (G).
>>>>>>> settle-sleeps

<<<<<<< unknown-annotation-warning
||| claude [recommend] The parser appends a `td.Warnings` entry for an `@` key it does not know, as it does for a bad `@media.send_cn` value (`parser.go:510`) or `@cseq` before any step (`:147`); `run.go:222` already prints them. Scenario authors see a typo instead of a silently ignored line; a key removed by D1 is reported the same way.
||| user [accept] 2026-10-20.
=======
Decided: the parser warns on an unknown `@` key; phase 11, with the PEE corpus warning list handed to the user.
>>>>>>> unknown-annotation-warning

<<<<<<< sdp-helper-semantics
||| claude [recommend] One semantics for the `pkg/sdp` helpers, chosen so diago's and the DUT's own bodies (CRLF, well formed, one audio section first) read and rewrite exactly as today: accept CRLF and LF and trim trailing spaces; readers use the first audio section with a non-zero port, and for direction the media line over the session line, last one wins; encoding names compare case-insensitively; a payload type counts only when the `m=` line lists it; a clockless `a=rtpmap` is ignored; `o=` ids must be numeric and in range; one suite table accepts both AES-256 spellings. Every rewriter emits CRLF with blank lines dropped (RFC 8866 §5), as `stampOrigin` and `setCN` do today, and edits the audio section only. What changes: `advertiseSDPOrigin` and `applySDP` on an LF or blank-lined input body, the assert readers on a video or declined section, and the malformed-input rows in G. No scenario in sipmaid or PEE reaches any of them; the golden and the DUT suite confirm.
||| user [accept] 2026-10-19.
=======
Decided: one semantics as recommended; the copies merge into `pkg/sdp` in phase 2.
>>>>>>> sdp-helper-semantics

## Baseline after phase 13

Same methods as the Baseline table, rerun on 615d561 and on the phase 13
tree: line counts over `*.go`, comment lines starting `//`, function spans
from `go/ast`, and the phase 0 extra-linter config (tests included).

| Measure | 615d561 | Phase 13 |
|---|---|---|
| Go, non-test | 28,506 lines; largest `diago.go` 6,492 | 27,053 lines; largest `pkg/runner/runner.go` 2,069 |
| By package, non-test | endpoint 11,652, runner 3,251, dialog 2,124, media 1,779, assert 1,633, parser 1,484, validate 1,254, root 980 | endpoint 10,677, runner 3,106, dialog 1,961, media 1,538, assert 1,553, parser 1,256, validate 1,119, root 835 |
| Go, test | 34,461 lines | 34,627 lines |
| Comment lines, non-test | 6,473 (23%) | 5,881 (22%) |
| Comment lines naming review rounds | 219 in 22 files | 0 |
| Functions | 977; 11 over 200 lines, 10 between 100 and 200 | 1,067; 2 over 200 lines (`buildRequest` 283, `handleRequest` 224), 16 between 100 and 200 |
| `go fix -diff ./...` | 89 hunks in 20 files | 0 |
| dupl | 93 (10 non-test) | 23 (0 non-test) |
| gocognit > 20 | 56 | 66 |
| goconst | 249 | 290 |
| gocritic | 204 (hugeParam 105) | 183 (hugeParam 123, kept by D3) |
| modernize | 64 | 0 |
| revive `exported` (missing doc) | 104 | 102 |
| `time.Sleep` | 6 production, 37 tests | 2 production (`copySettle`, `mediaTail`), 4 tests |
| Statement coverage, `-coverpkg=./...` | 83.3% | 84.8%; `session.go` 9 of 51 funcs at 0%, `endpoint.go` Mock 15 at 0% |

gocognit and goconst rose with the split functions and the new tests;
hugeParam rose with the larger by-value structs D3 kept.
