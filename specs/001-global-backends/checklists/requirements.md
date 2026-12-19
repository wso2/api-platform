# Specification Quality Checklist: Global Backends (phase 1, gateway)

**Purpose**: Validate specification completeness and quality before proceeding to planning
**Created**: 2026-12-14
**Feature**: [spec.md](../spec.md)

## Content Quality

- [X] No implementation details (languages, frameworks, APIs)
- [X] Focused on user value and business needs
- [ ] Written for non-technical stakeholders
- [X] All mandatory sections completed

## Requirement Completeness

- [ ] No [NEEDS CLARIFICATION] markers remain
- [X] Requirements are testable and unambiguous
- [X] Success criteria are measurable
- [X] Success criteria are technology-agnostic (no implementation details)
- [X] All acceptance scenarios are defined
- [X] Edge cases are identified
- [X] Scope is clearly bounded
- [X] Dependencies and assumptions identified

## Feature Readiness

- [X] All functional requirements have clear acceptance criteria
- [X] User scenarios cover primary flows
- [ ] Feature meets measurable outcomes defined in Success Criteria
- [X] No implementation details leak into specification

## Notes

- **Implementation details.** The FRs and SCs name no language, framework, protocol or internal
  component. Some acceptance scenarios and edge cases quote the user-visible contract: status
  codes, the error code 905008, the `x-error-id` header, field paths such as
  `spec.upstream.main.ref`, the warning code `BACKEND_TEMPLATED`, and the `ap gateway apply`
  command. They do so because the product is an API gateway and these are what its users see and
  test against. Each one is in the published docs (wso2/docs-api-platform#840).
- **Audience.** The spec is written for gateway operators and API developers, not for
  non-technical stakeholders. The Background section is the plain-language summary. The item is
  left unchecked on purpose.
- **Open markers.** Three [NEEDS CLARIFICATION] markers remain, in Open Questions 1–3:
  - performance targets;
  - the 503 window during a Backend update;
  - the dynamic-endpoint behaviour change.
  The feature is already implemented, so this spec records these questions rather than blocking
  on them. They need answers before release, not before planning.
- **Measurable outcomes.** The evidence for SC-001 to SC-009 is the runs of 14 Dec 2026, on
  images built from the branches rebased onto `main` at 685f7ad78 (#4265 with #4592, #4649 and
  #4534):
  - `@backend-management` (GWBE-001 to GWBE-012), `@sandbox-routing` and
    `@policy-upstream-path` on SQLite, PostgreSQL and SQL Server, all passing;
  - GWBE-013 and GWBE-014 (CLI apply) on all three databases;
  - the audit block on SQLite, including GWAUD-005 (SC-009);
  - the `backends` DDL and its `next/` migration step checked on PostgreSQL 16 and SQL Server;
  - a scripted end-to-end walkthrough of the feature (183 checks), on the same code.
  The dynamic-endpoint policy suite passed on 14 Dec 2026 on images built from #4265: 169
  scenarios in 28 runs on SQLite, PostgreSQL and SQL Server. A first local performance comparison
  ran the same day with one Backend; the perf-lab run and 1k and 10k Backends are not measured
  yet.
- **SC-008 is met** (2026-12-14). The management API is covered by handler tests and the GWBE
  scenarios, replicas by `pkg/backend` syncer tests, Kubernetes by the operator's controller
  tests, immutable files by `pkg/immutable/backend_loader_test.go` (T053), and the CLI by the
  GWBE-013 and GWBE-014 integration scenarios (T054).
