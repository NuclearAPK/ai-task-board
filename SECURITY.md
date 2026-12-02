# Security Policy

## Supported versions

Only the latest release receives security fixes.

## Reporting a vulnerability

Please do not open a public issue. Use
[GitHub private vulnerability reporting](https://github.com/NuclearAPK/ai-task-board/security/advisories/new).
You should get a reply within 7 days.

## Design notes

- Without a password the service works only on the loopback interface.
  Binding to other interfaces requires `--allow-remote` and a password.
- Passwords are stored as argon2id hashes, tokens as SHA-256 hashes; neither
  is logged or returned after creation.
- The Jira token is read from the environment and is never written to the
  database, logs, events or API responses.
