# Late forked 2xx

## Goal

Reproduce, then fix, the stage hangup failure of 2026-11-17: a carrier sends
a second 200 OK for one INVITE with a new To-tag 23 s after the first (a
forked 2xx, RFC 3261 §13.2.2.4). FreeSWITCH ACKs it and BYEs it. The PEE
OpenSIPS loops that BYE to itself until 483, so the carrier never gets it and
the extra call stays up.

Constraint: nothing changes for a scenario without a second 2xx.

## Evidence

- `~/PEE_exRUX….pcap` (peeredge side): branch `cd21f841` gets a 500, then 28 s
  later a 200 with To-tag `gK0cd3597b`; Perimeter forwards it to PEE.
- Stage public-zone capture (`…/5b51c0d8…/scratchpad/cap/stage-dallas-public-zone-1-92aa7f12c8.pcap`,
  18:53:08): the extra 200 (`gK0c8b6b21`) reaches FreeSWITCH. FreeSWITCH's ACK
  leaves for the carrier on the first pass. Its BYE (`CSeq 2147483647`) keeps
  `sip:10.244.0.90:6060;did=01e.65eb1834` and FreeSWITCH's Via, and OpenSIPS
  sends it to itself on 6060, one Via more and one Max-Forwards less per pass.
- Cause, OpenSIPS 3.6 `modules/dialog/dlg_hash.c` `next_state_dlg`, case
  `DLG_EVENT_REQBYE`: a downstream BYE on a leg other than
  `legs_no[DLG_LEG_200OK]` leaves the state confirmed ("the BYE must be
  received on the same leg as the 200 OK"). `dlg_onroute` then runs no
  callback for it (only REQ, ACK and PRACK reach `DLGCB_REQ_WITHIN` in a
  confirmed dialog), so `topology_hiding` never strips the Vias or rewrites
  the R-URI to the leg's contact. The ACK, an `DLG_EVENT_REQACK`, does.

## Design

### Scenario

```
UAC->>DUT: INVITE
DUT->>UAS: INVITE
UAS->>DUT: 200 OK
%% @branch a
DUT->>UAC: 200 OK
%% @branch a
UAC->>DUT: ACK
%% @branch a
DUT->>UAS: ACK
%% @branch a
UAS->>DUT: 200 OK
%% @branch b
DUT->>UAC: 200 OK
%% @branch b
UAC->>DUT: ACK
%% @branch b
DUT->>UAS: ACK
%% @branch b
UAC->>DUT: BYE
%% @branch b
DUT->>UAS: BYE
%% @branch b
UAS->>DUT: 200 OK
%% @branch b
DUT->>UAC: 200 OK
%% @branch b
```

The second `200 OK` is a line of its own, on another `@branch`.

### UAS: a 2xx on another branch

sipgo keeps an INVITE server transaction in Accepted for Timer L (64*T1,
32 s) after its first 2xx and sends each further 2xx the UAS passes it
(RFC 6026 §7.1, `transaction_server_tx_fsm.go` `inviteStateAccepted`).
sipmaid drops the transaction at the first final today. It keeps an INVITE
answered with a 2xx as accepted; a 2xx step on a `@branch` other than the one
that answered takes it and responds on the same transaction, with that
branch's To-tag. Past Timer L the step fails: the transaction is gone. Over
TCP, TLS and WS sipgo ends the transaction when its handler returns, so a
controlled UAS sends a further 2xx over UDP only (`forked_2xx_transport`).
A request the UAS receives whose To-tag names another branch of the active
dialog's call goes to that branch (`inboundDialog`).

### Runner pairing

A 2xx step on a new `@branch` after its INVITE's 2xx pairs with that INVITE,
unless a request open on that branch is what it answers, and its ACK is owed
like the first. A pending request keeps its `@branch` for this.

### UAC

A 2xx with a new To-tag reaches a step while the INVITE's drain lives (Timer
M, 32 s). A request with `@branch` goes on the dialog of the branch that label
was bound to on receipt; branch-zero (the first tagged response, when the
proxy's 100 carries no tag) is promoted back to as well.

### Validation

Every 2xx to an INVITE that gets more than one names a `@branch` of its own,
the first included (`forked_2xx_branch`); the same branch again is a
retransmission (`@retransmit`).

## Phases

1. sipmaid: runner pairing, the UAS accepted transaction, UAC receive, a
   loopback scenario. Tag.
2. Reproduce on the compose DUT (`e2e/tests/dut-late-fork-2xx.md`): the BYE on
   branch b never reaches the UAS. Not committed while it fails.
3. OpenSIPS dialog fix: a BYE to a confirmed secondary callee leg runs the
   within-dialog callbacks for that leg and leaves the dialog up; a later
   compose DUT image with it; the phase-2 scenario passes and is committed.
4. PEE: OpenSIPS image bump, a loop guard in the in-dialog block (a request
   still addressed to us with no Route is answered 481), the scenario in
   `e2e/sip`.

## Decisions

- A late 2xx goes on the accepted transaction, not a raw transport write: the
  transaction layer's own behavior, bounded by Timer L.
- Its own line with `@branch`, as every other forked response.
- The first 2xx names a branch too: only then does the UAS keep the
  transaction, so no other call pays for it.
- Teardown and the end-of-call check cover every answered branch a
  `@branch` label names: two forked 2xx leave two calls.
- UDP only for a controlled UAS's further 2xx, rather than holding the
  INVITE's handler on reliable transports: the carrier case is UDP.
- Not covered: an unlabeled first 2xx hidden from validation behind a request
  still open; a late 2xx to the initial INVITE after an in-dialog re-INVITE
  inside Timer L (the runner pairs it with the re-INVITE), and requests open
  at once on two branches in one direction (pairing is last in, first out,
  and keys no branch).
