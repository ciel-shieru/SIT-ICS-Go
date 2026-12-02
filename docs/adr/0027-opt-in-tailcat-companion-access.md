# ADR-0027: Opt-in Tailcat Access for the Companion API

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

The companion app needs private remote access to the timetable, status and refresh API without exposing the normal HTTP server to the network. The existing server binds to a configured address and serves ICS and JSON endpoints (ADR-0014, ADR-0021 and ADR-0023). Its bind-address and network-boundary controls do not establish an individual companion device's identity. Pairing must also work on a headless host or through `docker exec`, without requiring the operator to authenticate to PeopleSoft first.

The access boundary must be opt-in, survive a restart, require explicit local approval for each device, and restrict refresh requests per device. The QR code is a temporary invitation, not authorization to read timetable data. This decision covers the SIT-ICS-Go server and pairing contract; it does not prescribe changes to the mobile application.

## Decision

When `SERVER_ADDR=tailcat`, embed the signed Tailcat v0.8.0 library and serve only a dedicated Tailcat HTTP listener. Other `SERVER_ADDR` values retain the existing direct HTTP mode and endpoint behavior. Tailcat mode does not also start the direct HTTP listener. Use Go 1.27.4, required by that Tailcat release; the existing Rod baseline has been tested with this version. Earlier Tailcat releases compatible with Go 1.26.5 lack the PSK and authenticated peer API needed by this design.

The permanent listener exposes only `GET /wakey-sitizen/timetable.json`, `GET /status`, and `POST /refresh`. Require both an authenticated WireGuard peer and its corresponding bearer credential on every request. Associate the peer obtained from `Server.PeerKey(RemoteAddr)` in HTTP connection context with the stored device credential; do not trust a caller-supplied device identifier or forwarding header. `AllowClient` admits only stored device public keys. Limit refresh to one request per minute per device. The endpoint contracts of ADR-0021 and ADR-0023 otherwise remain applicable. ICS and all other routes are unavailable on this listener.

Store the server WireGuard private key, preshared key (PSK), pinned DERP region/address material, and device public keys and credential hashes in private, atomically replaced local state. Default to a stable per-user configuration directory and allow a state-directory override for containers. Preserve state across restarts; failure to load or durably save valid state must fail closed rather than silently replace identity or admit a device. Treat the state directory and its backups as sensitive. The DERP map source may be configurable, but a paired server's identity and pinned connection material must not silently change as a consequence of a map update.

Pairing uses an independent temporary Tailcat listener with ephemeral key and PSK, and a random, single-use, five-minute invitation token encoded in a versioned QR protocol. Print a fresh QR to stderr immediately and every five minutes while no device has successfully used its bearer on the permanent listener. A `qr` subcommand issues a new five-minute QR even when devices are already paired. The [pairing protocol](../tailcat-companion.md) documents its encoding and the connection material, expiry and token needed to reach the temporary listener; it does not include the permanent server private key, permanent PSK or device bearer credentials.

An authenticated temporary WireGuard peer presents the invitation and requests pairing. A local operator explicitly runs `approve <request-id>`; approval alone does not disclose credentials to another peer. Only that same peer can claim the result, and only after its membership and credential hash have been durably saved. The claim supplies the permanent server address and the new device's bearer credential and connection material over the authenticated temporary channel. Reject expired or replayed invitations and reject claims from other peers; allow the same peer and finish token to retry a claim until expiry; a failed save must not yield usable credentials. The first authenticated permanent request confirms pairing. Request IDs identify pending requests, not authorization by themselves. Do not log tokens, PSKs, private keys or bearer credentials.

The running server provides local control via an ephemeral TCP listener bound to `127.0.0.1`, discovered through an owner-only, atomically written control file containing its address and a random control token. Authenticate each request and response with token-keyed MACs and a fresh client nonce, without sending the token over the connection. Protect the file and state against access by other local users, and clean up stale control information safely. `qr` and `approve` contact this control endpoint before keyring access or ADFS authentication, so they can be run in the same container with `docker exec`. Local account or container access to the control token is an administrative trust boundary.

## Alternatives Considered

- **Keep the direct HTTP server and rely on network controls.** This avoids a new dependency and pairing protocol, but does not provide per-device identity or the requested private access boundary.
- **Expose the existing complete HTTP server over Tailcat.** This reuses all existing routes but gives companion devices unnecessary access to ICS and other endpoints and increases the authenticated attack surface.
- **Use an external VPN or reverse proxy for authentication.** This can provide private access without an embedded overlay, but introduces a separately managed service and does not provide the requested built-in QR and local approval workflow.

## Consequences

- Direct deployments retain their current bind and endpoint semantics. Tailcat mode intentionally narrows the endpoint set, amending ADR-0014 and ADR-0021 only for this mode and adding authentication and per-device refresh limits to ADR-0023 in this mode.
- Go and Tailcat upgrades, transport compatibility, DERP availability and the versioned pairing contract become maintenance obligations. Pairing and access depend on network reachability; a lost or corrupted state directory can require devices to pair again. State backup and recovery must preserve its confidentiality and integrity.
- Possession of an invitation does not replace local approval, and possession of a bearer alone does not authenticate a different WireGuard peer. Compromise of the local state or administrative control boundary can nevertheless compromise access.
- Pairing state and credentials must remain private and must not be committed to the repository. No existing accepted ADR is rewritten.

## Related ADRs

- [ADR-0002](0002-configuration-env-vars-and-cli-flags.md): configuration precedence.
- [ADR-0014](0014-xsite-ics-http-endpoints.md): direct-mode ICS endpoints.
- [ADR-0021](0021-wakey-sitizen-json-timetable-endpoint.md): timetable JSON contract.
- [ADR-0023](0023-server-status-and-manual-refresh-endpoints.md): status and refresh semantics.
