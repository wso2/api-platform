Please adhere to the WSO2 Secure Coding Guidelines for implementation details and best practices: [https://security.docs.wso2.com/en/latest/security-guidelines/secure-engineering-guidelines/secure-coding-guidlines/introduction/](https://security.docs.wso2.com/en/latest/security-guidelines/secure-engineering-guidelines/secure-coding-guidlines/introduction/)

| General Information |  |
| :---- | ----- |
| Submitted by | Shamly Shanawaz |
| Submitted date | 2026-12-16 |
| Product and version | API Portal 1.1.0 |
| Reviewed and approved by | NOT ANSWERED |
| Reviewed date | NOT ANSWERED |
| Github issue | NOT ANSWERED |
| Public PR | https://github.com/wso2/api-platform/pull/4639 |
| **Authorization & Access Control** (*Complete if introducing or modifying REST APIs)* |  |
| **Authentication**: Is authentication required for all exposed API endpoints? | Yes. Management needs an administrator's token or session; publishing needs a shared key. |
| **Authentication Mechanism:** How is authentication enforced? | `authResolver` in `portals/api-portal/src/middlewares/authMiddleware.js` runs before every REST endpoint and refuses a shared key that matches nothing with 401. |
| **Privilege Level Defined:** What privilege level is required for the endpoints? (Admin, Publisher, Subscriber, Internal/System, Anonymous) | Managing keys: organization administrator. Publishing with a key: the internal role `platform-api-system`. |
| **Least Privilege Enforcement:** Is access restricted to the minimum required privilege? (Lower-privileged roles must NOT gain unintended access.) | Yes for managing keys: the scope `dp:portal_access_key:manage` is given only to administrator roles, and shared keys are refused. A key itself has all the rights the instance key has, in its one organization; there are no per-key permissions. |
| **Resource Ownership Check (BOLA / IDOR):** When accessing a resource using an ID in the URL, does the system verify that the authenticated user has permission to access that specific resource? *(Example: Preventing User A from accessing another user’s order via `/api/orders/{orderId}`)* | Yes. Each query of a Portal Access Key filters by the caller's organization (`src/dao/portalAccessKeyDao.js`). Another organization's id is answered with 404. |
| Is case sensitivity consistently enforced for user identities and role checks during authorization and other validations? | Keys are compared by their hash, and only lowercase hexadecimal is accepted. The feature adds no comparison of user names; roles are checked by the portal's existing code. |
| **Cross-Tenant Isolation:** Does the feature strictly enforce tenant boundaries? (e.g., preventing Tenant A from accessing Tenant B resources) | Yes. The organization comes from the key, and no request field changes it. Covered by API tests with two organizations. |
| **Mass Assignment Protection:** Are strict DTOs / whitelists used to prevent users from submitting unintended fields (e.g., `is_admin: true`)? | Yes. Only `displayName` is read from a create request. Rotate has no body. |
| **User Input & Web Protection** |  |
| **Output Encoding (XSS Prevention):** If user-provided data is rendered in the UI (stored or reflected), is it contextually encoded to prevent XSS? | Yes. Names are escaped by the template, and the script writes them with `textContent`. |
| **SSRF Prevention:** If the server fetches user-provided URLs, are they validated against a strict allow-list? | N/A - the feature fetches no URL. |
| **XXE Prevention:** If parsing XML, are DTDs and external entities explicitly disabled using secure XML parser configurations? | N/A - the feature parses no XML. |
| **Database & Injection Prevention** *(Complete if interacting with the system Databases.)* |  |
| **Parameterized Queries:** Are prepared statements used everywhere in all the database queries? | Yes, for every value. |
| **Dynamic Query Validation:** If table names, column names, or query fragments(eg: ‘dec’ and ‘ace’ sorting orders, multiple property map validation) are dynamic, are they validated against a hardcoded whitelist? | Yes. Table names are constants in the code; no name comes from a request. |
| Do the queries can be performed by the minimum DB permissions recommended for the product? | The feature needs SELECT, INSERT, UPDATE and DELETE. Creating the tables needs the rights the schema file already needs. |
| **File Processing & Resource Safety**  *(Complete if handling uploads, downloads, or parsing files.)* |  |
| **Path Traversal Protection:** Are filenames and externally provided paths sanitized to prevent path traversal attacks? *(e.g., blocking `../` in input paths/file names)* | N/A - the feature handles no files. |
| **File Type Validation:** Is file type validated using content (magic bytes), not only extension? | N/A - the feature handles no files. |
| **File Size Limits:** File Size Limits Enforced as per the requirement? | N/A - the feature handles no files. |
| Are uploaded files stored outside executable directories? | N/A - the feature handles no files. |
| **Zip Slip Protection:** Are archives extracted only into a controlled temporary directory with strict path validation to prevent directory traversal? | N/A - the feature handles no files. |
| **Credential & Default Configuration Management** |  |
| **New Credentials Introduced:** Does this feature introduce any new passwords, keys, tokens, certificates, or other credentials? | Yes: Portal Access Keys, created by an administrator. |
| **Default Credentials Handling:** If default credentials are introduced, are they securely generated (not hardcoded or weak defaults)? | No default credential is introduced. Keys are 32 bytes from `crypto.randomBytes`. |
| **Product Hardening Documentation:** Are all new credentials (including defaults) documented in the Product Hardening Guide with clear instructions to reconfigure or rotate them before production use? | Rotation and revocation are documented in `portals/api-portal/docs/administer/portal-access-keys.md`. Product Hardening Guide: NOT ANSWERED. |
| **Secure Coding & Operational Safety**  *(Mandatory for all implementations.)* |  |
| **Sensitive Data in Logs:** Any passwords, API keys, tokens, or PII logged?  If logging is mandatory, is proper masking applied? | No. Logs and audit entries name a key by its id, never the raw key. |
| **In-Memory Sensitive Data Handling (Heap Inspection Protection)** Are sensitive data (e.g., passwords, encryption keys, tokens) stored using mutable data types (e.g., `char[]`) instead of immutable types like `String`, and explicitly cleared from memory immediately after use to prevent heap inspection attacks? | No. Node.js strings are immutable and cannot be cleared. A raw key is held only while its request is handled. |
| **Response and error Handling:** Are client responses generic, and server information or stack traces remain internal? | Yes. Failures answer with a generic message; the cause is only logged. |
| **Secrets Management:** No hardcoded credentials. Stored in Secret Manager / Vault / Env. | No hardcoded credentials. The database holds only SHA3-256 hashes. |
| **Third-Party Dependency Scan:** Have any newly introduced libraries been scanned for known vulnerabilities and received the required approvals? | N/A - no library is added. |
