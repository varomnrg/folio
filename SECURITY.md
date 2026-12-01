# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub: **Security → Report a vulnerability** on
this repository. Do not open a public issue. You should get an answer within a week. Fixes are
released as patch versions and noted in the CHANGELOG.

## Supported versions

The latest release of the current major version.

## In scope

- Escaping the artifact sandbox: reading folio's cookies, calling the dashboard, the API or another
  artifact from artifact content.
- Bypassing authorization: viewing private, password-protected or shared artifacts without the
  right; using an operator or member token on the wrong site; writing saved data without the owner's
  or a share's permission; the operator reading a member's private content or saved data.
- Sign-in and session flaws: reusing or forging sign-in links, session fixation, open redirects.
- Making folio send email to addresses no one invited or shared with, or beyond its limits.
- Storing visitor IP addresses or other identifiers that the README says folio does not keep.

## Out of scope

- What a published artifact itself does when opened (folio hosts the HTML its owner publishes).
- Attacks that need access to the server, the database file or the private network.
- Missing hardening on a deployment that ignores the self-hosting guide (for example a private site
  exposed to the internet).
