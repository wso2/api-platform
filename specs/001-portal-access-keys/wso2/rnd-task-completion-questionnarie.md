| General Information |  |
| :---- | :---- |
| Submitted by | Shamly Shanawaz |
| Submitted date | 2026-12-16 |
| Product and version | API Portal 1.1.0 |
| Reviewed and approved by | NOT ANSWERED |
| Reviewed date | NOT ANSWERED |
| Short description about the task | Keys that an organization's administrator creates so that control planes can publish into that organization of the API Portal. |
| Github issue | NOT ANSWERED |
| Any email subjects and/or proposal docs related to the task | NOT ANSWERED |
| Architecture review done? Add link to notes. | NOT ANSWERED |
| Code review done? Add link to PR and review notes. | In progress: https://github.com/wso2/api-platform/pull/4639 |
| Security review done? Add link to notes. | NOT ANSWERED |
| Behavioural Changes |  |
| Has any APIs or interfaces been changed during this task? Provide details. | Six new REST endpoints under `/portal-access-keys`, and a new Settings panel. No existing endpoint changes. |
| Has new configurations been introduced or the behaviour of existing configurations changed? Provide details. | New: `portal_access_keys.enabled` (default true), `portal_access_keys.max_keys_per_group` (default 3) and `settings.hidden_sections` (default empty). No existing configuration changes. |
| Database Changes |  |
| Has any changes to database schema been introduced during this task? Provide details. | Two new tables, `portal_access_key_groups` and `portal_access_keys`. No shipped table changes. |
| If any changes were introduced, mention the types of databases they were tested with. | PostgreSQL and SQL Server with the API tests; SQLite with the portal's own tests. |
| If any changes were introduced, were all database schemas updated accordingly? Provide PR links. | Yes, the PostgreSQL, SQLite and SQL Server files: https://github.com/wso2/api-platform/pull/4639 |
| If any changes were introduced, have they been considered in the migration scripts? If not, why? If yes, provide details and links. | No. The portal has no migration scripts yet. The operator runs the schema file again; until then the feature is off. |
| Security |  |
| Explain the security aspects of the task. For example how the services etc. are secured. | Keys are random, shown once and stored as hashes. A key decides its organization and cannot manage keys. See the Security Impact Review Questionnaire. |
| What are the minimum permission needed by a user to use the feature? | `dp:portal_access_key:manage` to manage keys, which administrator roles have. A control plane needs only its key. |
| Tests |  |
| Describe the types of tests implemented and provide links to PRs. | Unit, API and browser tests: https://github.com/wso2/api-platform/pull/4639 |
| Were any existing test cases changed during this effort? If yes, please explain why. | NOT ANSWERED |
| Have you tested this across different operating systems? Provide details. If not, explain why. | No. The portal is delivered as a Linux container, which is what the API and browser tests run. |
| Performance |  |
| Why do you think this doesn’t impact the performance of the existing capabilities of the product? If this has an impact, has it been discussed with the leads. Provide details. | The instance key is checked first, without the new lookup. A Portal Access Key costs one indexed lookup per call, and its last use is written at most every five minutes. Discussed with the leads: NOT ANSWERED. |
| If this is a performance sensitive task, have necessary performance tests been conducted? Provide evidence. | No performance test was run. |
| Documentation |  |
| Has the documentation completed for this task? Provide links to PRs and the respective documentation page. | Yes: `portals/api-portal/docs/administer/portal-access-keys.md` and `docs/rest-apis/api-portal/portal-access-keys.md`, in https://github.com/wso2/api-platform/pull/4639 |
| Does this have an impact on the existing documentation? If so, have they been updated accordingly? Provide links to PRs. | Yes: the multi-organization guide and the REST API overview are updated in https://github.com/wso2/api-platform/pull/4639 |
| Customer Impact |  |
| Explain why this task doesn’t impact the existing customers of the product. If this has an impact, has it been discussed with the leads? Provide details. | The instance key and every existing endpoint work as before, and no key exists until an administrator creates one. |
| Migration Impact |  |
| Explain why this task doesn’t impact the smooth upgrade flow of the product. | The portal starts and works on a database without the new tables. The feature turns on after the schema file is run and the portal is restarted. |
