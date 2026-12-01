# Security policy

## Supported versions

Only the latest release gets security fixes.

## Report a vulnerability

Please do not open a public issue. Open a **confidential issue** on
<https://gitlab.com/yagizkambak/glabby/-/issues/new> (tick "This issue is
confidential"). Include the version (`glabby version`), what you did, what
happened and, if you have one, a minimal reproduction. Remove tokens, host
names and project names first.

You get an answer as soon as possible; this is a project of one person, so
please allow a few days.

## What glabby protects

- glabby never puts the token in argv, logs, errors, the config file or the
  copied diagnostics, and a copied command never contains the token itself. A
  keyring token is bound to its host and is sent to no other host.
- Text from the server is cleaned before it is drawn, so it cannot send terminal
  escape sequences.
- API answers are bounded in size, number of items and time; downloads are
  bounded in size and stopped when they stall.
- Copied commands are built only from names that pass a strict grammar.
- Telemetry is off until you say yes and never contains GitLab content.

## Known limits

- Processes of the same user can read the environment and the memory of glabby.
- The copied `pip` command builds no sdist of the index, but a package whose
  metadata names a direct URL can still make pip start a build, and then the
  index URL with the token is in the arguments of a pip child process.
