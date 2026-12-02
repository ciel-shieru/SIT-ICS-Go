# Architecture Decision Records

This directory contains Architecture Decision Records (ADRs) for the SIT ICS Go project.

| Number | Title | Status | Date |
|--------|-------|--------|------|
| [0001](0001-adfs-authentication-and-peoplesoft-timetable-retrieval-via-http-client.md) | ADFS Authentication and PeopleSoft Timetable Retrieval | Superseded | 2026-09-01 |
| [0002](0002-configuration-env-vars-and-cli-flags.md) | Configuration via Environment Variables (Primary) with CLI Flags (Fallback) | Proposed | 2026-09-01 |
| [0003](0003-ics-generation-and-caching-strategy.md) | ICS Generation and Caching Strategy | Proposed | 2026-09-01 |
| [0004](0004-cron-scheduling-and-timezone-handling.md) | Cron Scheduling and Timezone Handling | Proposed | 2026-09-01 |
| [0005](0005-browser-abstraction-layer-with-rod.md) | Browser Abstraction via AuthBrowser Interface with Rod Implementation | Proposed | 2026-09-02 |
| [0006](0006-authentication-flow-and-context-isolation.md) | Authentication Flow with Isolated Browser Contexts and Rod Waiting Primitives | Proposed | 2026-09-02 |
| [0007](0007-error-handling-and-timeout-hierarchy.md) | Application-Facing Error Model with Wrapped Rod Errors | Proposed | 2026-09-02 |
| [0008](0008-testing-strategy-with-three-layers.md) | Three-Layer Testing Strategy with Mock AuthBrowser | Proposed | 2026-09-02 |
| [0009](0009-complete-peoplesoft-authentication-via-samlresponse-submission.md) | Complete PeopleSoft Authentication via SAMLResponse Submission | Proposed | 2026-09-03 |
| [0010](0010-natural-browser-redirect-for-adfs-peoplesoft-saml-exchange.md) | Natural Browser Redirect for ADFS→PeopleSoft SAML Exchange | Accepted | 2026-09-03 |
| [0011](0011-browser-based-timetable-fetch-instead-of-http-client.md) | Browser-Based Timetable Fetch Instead of HTTP Client with Cookie Injection | Superseded by ADR-0012 | 2026-09-03 |
| [0012](0012-peopleSoft-timetable-fetch-to-list-endpoint.md) | Switch PeopleSoft Timetable Fetch to SSR_SSENRL_LIST Endpoint | Proposed | 2026-09-05 |
| [0013](0013-brightspace-d2l-event-integration.md) | BrightSpace D2L Event Integration via Reused Browser Session | Accepted | 2026-09-08 |
| [0014](0014-xsite-ics-http-endpoints.md) | Xsite ICS HTTP Endpoints for BrightSpace Event Distribution | Accepted | 2026-09-08 |
| [0015](0015-codebase-restructuring-for-production-readiness.md) | Codebase Restructuring for Production Readiness | Accepted | 2026-09-08 |
| [0016](0016-secure-domain-validation-for-cookie-and-redirect-filtering.md) | Secure Domain Validation for Cookie and Redirect Filtering | Accepted | 2026-09-20 |
| [0017](0017-xsite-rebranding.md) | xsite Rebranding of External-Facing BrightSpace Artifacts | Accepted | 2026-09-20 |
| [0018](0018-json-request-logging-and-trusted-proxy-support.md) | JSON Request Logging and Trusted Proxy Support | Accepted | 2026-09-21 |
| [0019](0019-interactive-credential-retry.md) | Interactive Credential Retry on Desktop When Authentication Fails | Accepted | 2026-09-30 |
| [0020](0020-resilient-fetch-brightspace-on-peoplesoft-failure.md) | Resilient Fetch: BrightSpace Still Runs When PeopleSoft Timetable Fetch Fails | Accepted | 2026-10-03 |
| [0021](0021-wakey-sitizen-json-timetable-endpoint.md) | Wakey-SITizen JSON Timetable Endpoint | Accepted | 2026-10-06 |
| [0022](0022-multi-term-peoplesoft-timetable-fetch.md) | Multi-Term PeopleSoft Timetable Fetch | Proposed | 2026-10-16 |
| [0023](0023-server-status-and-manual-refresh-endpoints.md) | Server Status and Manual Refresh Endpoints | Proposed | 2026-10-21 |
| [0024](0024-append-sit-campus-address-to-in-campus-event-locations.md) | Append SIT Campus Address to In-Campus Event Locations | Accepted | 2026-11-27 |
| [0025](0025-exam-event-summary-course-code-and-exam-type.md) | Exam Event Summary: Course Code and Exam Type | Accepted | 2026-11-27 |
| [0026](0026-exclude-sit-campus-address-from-wakey-sitizen-json-location.md) | Exclude SIT Campus Address from Wakey-SITizen JSON Location | Accepted | 2026-11-27 |
| [0027](0027-opt-in-tailcat-companion-access.md) | Opt-in Tailcat Access for the Companion API | Accepted | 2026-12-02 |

## Superseded ADRs

- **ADR-0001**: Superseded by ADR-0005 and ADR-0006. Original decision (HTTP client) invalidated by verified ADFS behavior requiring JavaScript execution.
