# Operator administration

Accounts receive personal organizations. Shared organizations have explicit
owner/member access; current membership governs access, and removing the last
owner is refused. Use `organization create`, `member provision/set/remove`,
`repo create/update` and `publisher list/revoke/restore` through `operator`.
Select exact accounts, organizations and Repos; omission works only when exactly
one eligible target exists. Publisher restoration is explicit trusted operator
administration, not routine registration. Revocation cannot erase bytes already
downloaded by a client. There is no public operator HTTP endpoint.
