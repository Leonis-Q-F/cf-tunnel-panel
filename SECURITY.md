# Security policy

## Supported versions

Security fixes target the current `main` branch. Rebuild from the latest fixed commit to apply a fix. Older snapshots have no separate maintenance branch.

## Private reporting

[Report a vulnerability privately through GitHub Security Advisories](https://github.com/Leonis-Q-F/cf-tunnel-panel/security/advisories/new). Keep exploit details out of public issues and pull requests.

Include the affected commit, deployment method, prerequisites, expected and observed behavior, impact and steps to reproduce with synthetic data. Test only in an isolated environment you control. The scope includes the panel, its container, authentication, credential storage, API requests, origin probes and connector management. Report upstream vulnerabilities directly to the affected project.

Maintainers acknowledge reports in the private advisory, request any details needed for triage and coordinate disclosure with the reporter once a fix or mitigation is ready.

## Credentials and backups

Remove tokens, cookies, passwords, account identifiers and private hostnames from reports. Never attach `.env`, `setup.token`, `master.key`, databases or volume archives. Protect the original master key and encrypted data during backup and restore. Revoke exposed credentials promptly and replace affected tokens if the database and key were exposed together.
