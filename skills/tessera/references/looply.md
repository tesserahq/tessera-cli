# Looply connection and diagnostics

Configure `looply_url` and `looply_audience` as a pair in a profile, or use `TESSERA_LOOPLY_URL` and `TESSERA_LOOPLY_AUDIENCE`. Do not infer the Auth0 audience from the service URL. Looply has a distinct audience-bound login session:

```sh
tessera auth login --service looply --profile <profile>
tessera auth status --service looply --profile <profile> --agent
tessera doctor --service looply --profile <profile> --agent
```

Doctor reports readiness separately from the authenticated read of fixed contact-type metadata. It does not retrieve contact records or perform writes. The current CLI supports Looply profile/authentication/diagnostics only; contact, campaign, and list operations are not implemented. Run `tessera --help --agent` to discover the installed command tree.
