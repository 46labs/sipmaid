# Anonymous From and asserted identity

Status: Implemented in `be6af00` (#36, v0.1.46). v1.

## Goal

Author calls that withhold the caller's identity the way RFC 3323 §4.1.1.3
and RFC 3325 §9.1 describe: an anonymous From (`"Anonymous"
<sip:anonymous@anonymous.invalid>`), the real identity in
`P-Asserted-Identity`, and `Privacy: id`. A DUT under test should forward or
strip these per its trust domain; sipmaid has to be able to send them and
keep them consistent for the life of the dialog.

## Current behavior

- `@header P-Asserted-Identity: ...` and `@header Privacy: id` already go on
  the wire as written (`applyStepPayload`), and the receiver can assert them
  with `@assert.header`.
- The From URI user is overridable with the `From-User` pseudo-header. Its
  host is the endpoint's advertised address, or the participant's `domain=`,
  and its display name is the participant name. Neither can be set.
- `@header From:` appends a second From header; it is not an override.
- In-dialog requests rebuild From from the participant name and host on every
  send (`sendRequestOn`), so a From changed on the INVITE reverts on the BYE.
  RFC 3261 §12.2.1.1 requires the dialog's local URI there.

## Design

- Two pseudo-headers beside `From-User`: `From-Host` (host, optionally
  `host:port`) and `From-Display` (display name; empty string allowed for no
  display name). Read when building the From header of an out-of-dialog
  request and never sent as raw headers. The Request-URI and To are
  unchanged: the R-URI still addresses the target.
- The dialog records its local and remote parties when it is created: the
  UAC the From and To it sent, the UAS the To and From it received (RFC 3261
  §12.1.1), whole URIs. In-dialog requests carry them as From and To
  (§12.2.1.1), and STIR signs those. Overrides on an in-dialog step are
  ignored: a dialog's parties cannot change.
- Contact stays the endpoint's real address: it routes in-dialog requests.
  RFC 3323 §4.1.1.2 anonymizes Contact only for a privacy service, out of
  scope here.
- Validation: `From-Host` must parse as a host or host:port.

Example:

```
%% @header From-User: anonymous
%% @header From-Host: anonymous.invalid
%% @header From-Display: Anonymous
%% @header P-Asserted-Identity: <sip:+15551234567@carrier.example>
%% @header Privacy: id
UAC->>UAS: INVITE
```

## Tests

- Unit (default build): the From built for an out-of-dialog INVITE carries the
  overridden user, host and display name; the BYE that follows carries the
  identical From URI and display name; pseudo-headers are not on the wire.
- Two-party scenario `tests/anonymous-from.md`: the UAS asserts the received
  From, `P-Asserted-Identity` and `Privacy`; BYE from the UAC.
- Compose DUT scenario `e2e/tests/dut-anonymous-from.md`: what OpenSIPS
  forwards for the three headers, asserted at the UAS.

## Phases

1. Pseudo-headers, dialog-sticky From, validation, tests, README.

## Decisions

- Pseudo-headers over a full `@header From:` override: From carries the tag
  sipmaid owns, and the user part already works this way.
- The dialog's From is fixed at creation (RFC 3261 §12.2.1.1).
