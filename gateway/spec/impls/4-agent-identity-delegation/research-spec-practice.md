# Research: how production-grade feature specs are written, mapped against the in-house template

**Purpose.** Compare the in-house template (`~/.claude/skills/designing-feature-specs/references/spec-template.md`)
and quality bar (`.../references/quality-bar.md`) with established spec and design-doc practice. Find the
gaps, and propose subsections that close them without renumbering or renaming existing identifiers
(`D`, `S`, `O`, `N`, `G`, `Q`).
**Date checked:** 2026-12-10. Quotes are verbatim from the URL given.

---

## 1. Sources and what each contributes

| # | Source | What it adds | Key quote |
|---|---|---|---|
| R1 | Kubernetes KEP template, https://github.com/kubernetes/enhancements/blob/master/keps/NNNN-kep-template/README.md | Risks, test plan, graduation, upgrade/downgrade, version skew, **Production Readiness Review (PRR)**, drawbacks, alternatives | "The production readiness review questionnaire must be completed and approved for the KEP to move to `implementable` status." |
| R1a | (same) Feature enablement and rollback | Asks how to turn the feature on and off in a live system | "Can the feature be disabled once it has been enabled (i.e. can we roll back the enablement)?" · "What happens if we reenable the feature if it was previously rolled back?" · "Are there any tests for feature enablement/disablement?" |
| R1b | (same) Rollout, upgrade and rollback | How a rollout can fail and what triggers a rollback | "How can a rollout or rollback fail? Can it impact already running workloads?" · "What specific metrics should inform a rollback?" · "Was the upgrade->downgrade->upgrade path tested?" |
| R1c | (same) Monitoring requirements | SLIs and SLOs | "What are the reasonable SLOs (Service Level Objectives) for the enhancement?" · "How can someone using this feature know that it is working for their instance?" |
| R1d | (same) Scalability | Resource cost | "Will enabling / using this feature result in increasing time taken by any operations covered by existing SLIs/SLOs?" · "...non-negligible increase of resource usage (CPU, RAM, disk, IO, ...)" |
| R1e | (same) Troubleshooting | Behaviour when a dependency fails | "How does this feature react if the API server and/or etcd is unavailable?" · "What are other known failure modes?" · "What steps should be taken if SLOs are not being met to determine the problem?" |
| R1f | (same) Drawbacks / Alternatives / Risks | The case against | "Why should this KEP _not_ be implemented?" · "What are the risks of this proposal, and how do we mitigate? Think broadly." |
| R2 | Rust RFC template, https://github.com/rust-lang/rfcs/blob/master/0000-template.md | Motivation, guide-level vs reference-level explanation, drawbacks, rationale, prior art, unresolved questions, future possibilities | "Why should we *not* do this?" · "Why is this design the best in the space of possible designs?" |
| R3 | RFC 3552 (BCP 72), https://www.rfc-editor.org/rfc/rfc3552.html | How to write security considerations: attacks in and out of scope, stated assumptions, residual risk | Attacker has "nearly complete control of the communications channel" · authors "MUST document the assumptions that the security of this authentication method is predicated upon" · describe "the residual risk to the user or operator of that protocol after threat mitigation has been deployed" |
| R4 | RFC 2119 + RFC 8174 (BCP 14), https://www.rfc-editor.org/rfc/rfc8174.html | Normative keywords | Keywords apply "when, and only when, they appear in all capitals, as shown here." · "When these words are not capitalized, they have their normal English meanings" |
| R5 | Malte Ubl, "Design Docs at Google", https://www.industrialempathy.com/posts/design-docs-at-google/ | Goals and non-goals, alternatives, cross-cutting concerns, trade-offs | Non-goals are "things that could reasonably be goals, but are explicitly chosen not to be goals" · alternatives: "this section is one of the most important ones" · cover "cross-cutting concerns such as security, privacy, and observability" · the "sweet spot" is "around 10-20ish pages" |
| R6 | Istio community CONTRIBUTING, https://github.com/istio/community/blob/master/CONTRIBUTING.md | Two-stage doc: short RFC first, then the full design doc | "Any substantial design deserves a design document." · "Use the short-form RFC template to outline your ideas and get early feedback." |
| R7 | Envoy CONTRIBUTING, https://github.com/envoyproxy/envoy/blob/main/CONTRIBUTING.md | Runtime guards for behaviour changes; deprecation policy | A runtime guard "must be safe to flip true or false on running Envoy instances." · "Old code for behavioral changes will be deprecated after six months if no Envoy operators have raised concerns." · deprecation "may only be done when a replacement implementation and configuration path is available" |
| R8 | OWASP Threat Modeling Cheat Sheet, https://cheatsheetseries.owasp.org/cheatsheets/Threat_Modeling_Cheat_Sheet.html | Four questions, STRIDE, data-flow diagram (DFD) with trust boundaries | "What are we working on?" / "What can go wrong?" / "What are we going to do about it?" / "Did we do a good enough job?" · DFD shows "trust boundaries, data flows, data stores, processes" · STRIDE example for elevation of privilege: tampering with a JWT to change a role |
| R9 | OWASP Abuse Case Cheat Sheet, https://cheatsheetseries.owasp.org/cheatsheets/Abuse_Case_Cheat_Sheet.html | Abuse cases become numbered requirements and tests | An abuse case is "A way to use a feature that was not expected by the implementer" · abuse cases "serve as fuel for identification of concrete security tests" |
| R10 | OWASP Authorization Cheat Sheet, https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html | Deny by default; fail safely | "an application should be configured to deny access by default" · "Ensure all exception and failed access control checks are handled no matter how unlikely they seem." · failures must "not put the software into an unstable state that could lead to authorization bypass" |
| R11 | Google SRE book, Reliable Product Launches, https://sre.google/sre-book/reliable-product-launches/ and Launch Checklist, https://sre.google/sre-book/launch-checklist/ | Failure modes, degraded mode, staged rollout, capacity | "Can the service continue serving in degraded mode if one of its dependencies fails?" · "Almost all updates to Google's services proceed gradually, according to a defined process" · checklist: "Load test, end-to-end test, capacity per datacenter at max latency"; "Graceful degradation, how to avoid accidentally overrunning third-party services" |
| R12 | Michael Nygard, "Documenting Architecture Decisions", https://www.cognitect.com/blog/2011/11/15/documenting-architecture-decisions | Context / Decision / Status / Consequences; superseding | Consequences: "the resulting context, after applying the decision" · "If a decision is reversed, we will keep the old one around, but mark it as superseded." |
| R13 | RFC 8725 JWT BCP, https://www.rfc-editor.org/rfc/rfc8725.html | Threat list and requirements for token-validating features | "Libraries MUST enable the caller to specify a supported set of algorithms." · on any failed check "the entire JWT MUST be rejected" · "the relying party or application MUST validate the audience value" · threats: substitution attacks (2.7), cross-JWT confusion (2.8) |
| R14 | RFC 8693 Token Exchange, https://www.rfc-editor.org/rfc/rfc8693.html | Delegation risk and the `act` chain | "Any time one principal is delegated the rights of another principal, the potential for abuse is a concern." · "the consumer of a token MUST only consider the token's top-level claims and the party identified as the current actor" |

Not found: Envoy has no public design-doc template. It requires a design doc for major changes,
hosted in or linked from the tracking issue (R7). Istio's templates are Google Docs (R6) and are not
quoted here.

---

## 2. Checklist mapped against the in-house template

Legend: **Covered** = the template requires it and the quality bar checks it. **Partial** = the topic
appears but without the structure the sources ask for. **Gap** = not in the template.

| # | Section / criterion a production-grade spec needs | Source | In-house | Where / note |
|---|---|---|---|---|
| C1 | Summary, motivation, user-visible problem | R2, R5 | Covered | §1 Summary |
| C2 | Goals and explicit non-goals | R5 | Covered | §1.1 G, §1.2 N |
| C3 | Decision record: context, choice, consequences, rejected options | R12, R5 | Covered | §2 table + Appendix A. ADR "superseded" status is not modelled (Partial) |
| C4 | Alternatives considered, including "do nothing" | R1f, R2, R5 | Partial | Per-decision rejects exist. There is no whole-feature alternative and no do-nothing option |
| C5 | Drawbacks: why we should *not* do this | R1f, R2 | **Gap** | — |
| C6 | Guide-level vs reference-level explanation | R2 | Covered | §3.x.2 core model + YAML example; companion guides (H) |
| C7 | Normative language (MUST/SHOULD per BCP 14) | R4, R3 | **Gap** | §7 says "requirements, not suggestions", but keywords are not defined |
| C8 | Threat model: assets, actors, trust boundaries, DFD, STRIDE | R8, R3 | **Gap** | §7 lists requirements (S) with no threats they answer |
| C9 | Security assumptions and in-scope/out-of-scope attacks | R3 | **Gap** | — |
| C10 | Abuse cases with IDs that map to requirements and tests | R9 | Partial | §8 "Security and abuse" has tests, but no numbered abuse cases come before it |
| C11 | Residual risk after mitigations | R3 | **Gap** | — |
| C12 | Fail-closed / deny-by-default requirement | R10, R13 | Covered | Quality bar E "Every absent case fails closed"; §7 S1 |
| C13 | Token-specific checks (alg allow-list, aud, iss, typ, substitution, delegation chain) | R13, R14 | Partial | Feature-specific. Nothing prompts the author to walk the BCP threat list |
| C14 | Failure modes and dependency degradation (per dependency: behaviour, signal, test) | R1e, R11 | **Gap** | Observability covers signals; nothing lists dependency outages (IdP/JWKS down, controller unreachable, clock skew, cache cold) |
| C15 | Performance budget: latency added, CPU/memory, payload/size limits | R1d, R11 | **Gap** | §8 "Performance" is a bare heading with no budget to test against |
| C16 | SLIs / SLOs and how a user knows it works | R1c | **Gap** | §3.3 decides signals but not targets |
| C17 | Scalability and resource exhaustion (caches, fan-out, new API calls) | R1d, R11 | **Gap** | — |
| C18 | Feature enablement / disablement in a live system, and re-enable | R1a, R7 | **Gap** | The anti-pattern bans a component-wide switch. That is right, but the spec must still say how a feature is enabled and rolled back |
| C19 | Rollout plan: staged/canary, rollback triggers (metrics) | R1b, R11 | Partial | §9 Phasing covers *build* milestones, not *rollout* |
| C20 | Upgrade / downgrade, incl. persisted-state behaviour on downgrade | R1, R1b | Partial | §6 has version skew and compatibility notes; no downgrade path, no upgrade→downgrade→upgrade test |
| C21 | Version skew between components | R1 | Covered | §6 skew table; F "version skew in both directions" |
| C22 | Deprecations and breaking changes with replacement path | R7, R1b | Partial | §6 flags changed bodies; no deprecation timeline |
| C23 | Graduation / maturity criteria (experimental → GA) | R1 | **Gap** | §9 milestones have no exit criteria |
| C24 | Test plan incl. security, edge, ordering, contract | R1, R9 | Covered | §8 (stronger than KEP) |
| C25 | Fault-injection, load and upgrade tests | R1b, R11 | Partial | Missing as named shapes in §8 |
| C26 | Observability: metrics, traces, logs, diagnostics | R1c, R5 | Covered | §3.3 + quality bar G |
| C27 | Troubleshooting: what an operator does when the SLO is missed | R1e | Partial | Diagnostics exist; no runbook-level steps |
| C28 | Audit / non-repudiation (who acted on whose behalf) | R8 (STRIDE R), R14 | **Gap** | Logs are per-feature; no audit-trail requirement |
| C29 | Privacy / data classification (PII in claims, retention) | R5 | Partial | "What is never logged" exists; no data classification |
| C30 | Dependencies (external services, versions) | R1, R11 | Partial | Version floors in §6; runtime dependencies not listed |
| C31 | Open/unresolved questions with owner | R2 | Covered | §10 Q entries |
| C32 | Future possibilities | R2 | Covered | N entries "if it becomes a follow-on" |
| C33 | Verified claims, no TODOs | — | Covered | Quality bar B, C (beyond any external template) |
| C34 | Short-form pre-spec for early feedback | R6 | Covered | `research.md` + options papers |

**Summary.** The template is already strong on decisions, contracts, tests, observability and verified
claims. Its gaps are all *production* topics. These are the areas that KEP PRR, the SRE launch checklist
and RFC 3552 exist to force: threat model, failure modes, budgets and SLOs, enablement and rollback,
upgrade and downgrade, graduation, drawbacks, and normative language.

---

## 3. Recommended additions (subsections that keep the existing structure)

Rules followed: no existing section is renumbered except by appending; existing identifiers are
unchanged. New identifier letters are introduced only where items must be cross-referenced from §8:
`T` (threat), `A` (abuse case), `F` (failure mode), `P` (performance/SLO budget). None of them clashes
with `D S O N G Q`.

### 3.1 Header: normative language (C7)
Add one line under **Background**:
> **Conventions:** The key words MUST, MUST NOT, SHOULD, SHOULD NOT and MAY are to be interpreted as
> described in BCP 14 (RFC 2119, RFC 8174) when, and only when, they appear in all capitals.

Every `S` row and every fail-closed statement uses MUST / MUST NOT.
*Quality bar A:* "Requirements use BCP 14 keywords; lower-case 'must' does not appear in §7."

### 3.2 §1.3 Drawbacks and the do-nothing alternative (C4, C5)
Append after §1.2:
> ### 1.3 Drawbacks
> *Why we might not do this: cost, complexity, new attack surface, operational load. Then the
> do-nothing option and the strongest whole-feature alternative, each in two sentences, with a pointer
> to Appendix A for per-decision rejects.*

This keeps §2 as it is. Appendix A still holds per-decision rationale. Add to A.n entries an optional
"**Status:** Accepted | Superseded by Dk" line (R12). That way a reversed decision is kept and marked,
not deleted.

### 3.3 §3.4 Failure modes and degradation (C14, C27, C30)
Append after §3.3 Observability, as cross-cutting and stated once:
> ### 3.4 Failure modes and degradation
> *Open with the runtime dependencies (each external service, cache, controller, clock) and what the
> feature needs from each. Then one row per failure. "Fail-open" needs a D that justifies it.*

| # | Dependency / fault | Detected by | Behaviour (fail-closed / degraded / fail-open) | Client sees | Signal (§3.3) | Recovery | Test |
|---|---|---|---|---|---|---|---|
| F1 | IdP JWKS endpoint unreachable, cache warm | fetch error | serve from cache until `<max-stale>`, then MUST reject | `401` §5.2 body | `…_jwks_fetch_total{result="error"}` | auto on next fetch | §8 Fault injection |
| F2 | JWKS cache cold at startup | … | MUST reject (never accept unverified) | `401` | … | … | … |
| F3 | Clock skew beyond leeway | … | … | … | … | … | … |

Also include partial config push, controller unreachable, key rotation mid-flight, and a malformed but
signed token. Close with "**Operator steps when an SLO in §3.5 is missed**", a short ordered list
(R1e).
*Quality bar G/E:* "Every runtime dependency has at least one F row; every F row names its signal and
its test; no F row is fail-open without a D."

### 3.4 §3.5 Performance and capacity budget (C15, C16, C17)
Append after §3.4:
> ### 3.5 Performance, capacity and SLOs
> *Budgets the feature MUST stay within, measured how. Numbers, not adjectives.*

| # | Budget / SLI | Target (SLO) | Measured by | Test |
|---|---|---|---|---|
| P1 | Added p99 latency per request on the hot path | ≤ `<n>` ms at `<rps>` | `<histogram>` | §8 Performance |
| P2 | Memory per cached key/token | ≤ `<n>` | … | … |
| P3 | Max token / header size accepted | `<bytes>` → `431`/`400` | … | input matrix |
| P4 | New calls to external services per request / per minute | `<n>` | … | … |

Add a bullet list answering KEP scalability questions (R1d): new API calls, object size growth,
resource exhaustion (sockets, cache entries), and what bounds each one (cache cap, TTL, rate limit).
§8 Performance then has one test per `P`.

### 3.5 §6 split: delivery, enablement, rollout, upgrade/downgrade (C18–C22)
Keep §6's title and its existing content as §6.1 and §6.2. Append the rest:
> ### 6.1 Shipping order *(existing text)*
> ### 6.2 Version skew *(existing table)*
> ### 6.3 Enablement and rollback
> *How the feature is turned on in a live gateway (e.g. attaching the policy to an API: no global
> switch, per the anti-pattern). Whether enabling changes any default behaviour for existing traffic.
> How it is turned off, what happens to in-flight requests and persisted state, and what re-enabling
> does (R1a). If a behaviour change to existing traffic cannot be expressed as an opt-in resource, name
> the guard, its default, and the release in which the old path is removed (R7).*
> ### 6.4 Rollout and rollback triggers
> *Staged rollout (canary gateway / one environment first), and the specific metrics from §3.3 and
> budgets from §3.5 that trigger rollback (R1b, R11). How a rollout or rollback can fail.*
> ### 6.5 Upgrade and downgrade
> *Per persisted artefact (DB rows §4, CRD fields, generated config): what an older version does when
> it reads it. Downgrade MUST NOT turn a fail-closed resource into an open one. Name the
> upgrade→downgrade→upgrade test in §8.*
> ### 6.6 Deprecations and compatibility notes *(existing release-note flags, plus any deprecation
> with its replacement path and timeline)*

This reconciles with the "no component-wide switch" anti-pattern: enablement is derived from deployed
resources, but the spec must still *answer* the KEP enablement questions.

### 3.6 §7 restructure: threat model → abuse cases → requirements → residual risk (C8–C11, C13, C28)
Keep the `S` table and its IDs. Put the analysis that produces it in front of it:
> ### 7.1 Assets, actors and trust boundaries
> *Assets (signing keys, tokens, delegated rights, audit trail). Actors (end user, agent, client app,
> admin, attacker on the network, malicious tenant). An ASCII DFD with trust boundaries marked (R8).
> Security assumptions this feature is predicated on, each stated (R3): e.g. "the IdP's JWKS URL is
> TLS-protected and the gateway validates its certificate".*
> ### 7.2 Threats (STRIDE)
> | # | STRIDE | Threat | Boundary crossed | Mitigated by (S / D) | In scope? |
> *T rows for each STRIDE letter that applies. For token features, walk RFC 8725 §2 (alg confusion,
> substitution, cross-JWT confusion) and RFC 8693 §5 (delegation abuse, chain depth, only the current
> actor is authoritative). Out-of-scope attacks are listed with the reason (R3).*
> ### 7.3 Abuse cases
> | # | Abuser goal | Steps | Expected outcome | Proved by (§8) |
> *An abuse case is "a way to use a feature that was not expected by the implementer" (R9). Each A
> maps to at least one T and one test.*
> ### 7.4 Requirements *(the existing S table, unchanged; add a "Answers T/A" column)*
> ### 7.5 Audit
> *What is recorded for non-repudiation (who acted, on whose behalf, which delegation chain, decision),
> where, retention, and what is never recorded. Distinct from §3.3 debug logs.*
> ### 7.6 Residual risk
> *What remains after mitigations, and who accepts it (R3).*

*Quality bar E additions:* "Every T is mitigated by an S or D, or marked out of scope with a reason";
"every A names its test in §8"; "authentication assumptions are written down"; "residual risk is
stated"; "every validation failure, exception and dependency error denies (R10), and the spec names
the single place that maps them to the deny response".

### 3.7 §8 new test shapes (C20, C25)
Append three subsections alongside the existing `8.n` list:
- **8.n Fault injection.** One test per `F` row: kill/slow the dependency and assert behaviour, body
  and signal.
- **8.n Upgrade, downgrade and skew.** Upgrade→downgrade→upgrade with live resources (R1b); enable →
  disable → re-enable (R1a).
- **8.n Performance** (existing heading, now filled). One load test per `P` with the measurement
  method and the environment.

### 3.8 §9.1 Graduation criteria (C23)
Append to §9:
> ### 9.1 Graduation criteria
> *Per maturity level (e.g. experimental → default-available): exit criteria that are measurable.
> Which F and P rows are proved, which tests run in CI, which docs ship, and how long the feature
> has run on a canary with no rollback. KEP says GA criteria "must not include any functional,
> security, monitoring, or testing requirements" that were not already met earlier. So security
> requirements are met at the first level, not deferred.*

### 3.9 Appendix B: Production readiness answers (C16–C20, C27, C30)
Add after Appendix A, as a short answer sheet that points into the body rather than repeating it:

| Question (adapted from KEP PRR, R1) | Answer → section |
|---|---|
| How is the feature enabled / disabled in a live gateway? Can it be rolled back? | §6.3 |
| Does enabling change any default behaviour for existing traffic? | §6.3, §6.6 |
| What happens on re-enable after rollback? | §6.3 |
| How can rollout or rollback fail? Which metrics trigger rollback? | §6.4 |
| Was upgrade→downgrade→upgrade tested? | §8 Upgrade |
| How does an operator know the feature is in use, and working for their API? | §3.3 |
| SLIs and SLOs? | §3.5 |
| What dependencies does it have, and how does it behave when each is unavailable? | §3.4 |
| New external calls, resource growth, exhaustion risks? | §3.5 |
| Known failure modes and operator steps when SLOs are missed? | §3.4 |

*Quality bar new section I "Production readiness":* "Every row in Appendix B points at a section that
answers it; none reads 'N/A' without a reason."

---

## 4. Quality-bar additions in one place

| Section | New checklist item |
|---|---|
| A | BCP 14 conventions line present; requirements use upper-case keywords |
| A | §1.3 Drawbacks names the do-nothing option |
| E | Threat model (§7.1–7.3) exists; every T → S/D or out-of-scope with reason; every A → test |
| E | Security assumptions and residual risk stated (§7.1, §7.6) |
| E | Audit record (§7.5) defined separately from debug logs |
| E | Downgrade never weakens a fail-closed resource (§6.5) |
| F | Fault-injection, upgrade/downgrade and performance tests exist, one per F / P |
| G | Every runtime dependency has an F row; every F row has a signal |
| I (new) | §3.5 budgets are numbers; §6.3–6.5 answered; §9.1 exit criteria measurable; Appendix B complete |

New anti-patterns to strip:

| Pattern | Fix |
|---|---|
| "Should be fast" / "minimal overhead" | A `P` row with a number and a measurement |
| "If the IdP is down we return an error" | An `F` row: which error, which body, which signal, which test |
| Security section that lists controls but no threats | §7.2 T rows first; controls answer them |
| "Rollback: revert the release" | §6.3–6.5: what happens to persisted state and running APIs |
| Lower-case "must" in requirements | BCP 14 upper-case |
