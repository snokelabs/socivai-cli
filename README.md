# socivai

SociVai from the command line. Every tool of SociVai's API is a command, with the same name the MCP server uses, and
its help comes from the API's own description.

## Install

```
npx socivai help                 # Node 18 or later
brew install snokelabs/tap/socivai # macOS and Linux
```

Or download the binary for your system from the [releases](https://github.com/snokelabs/socivai-cli/releases).

## Use

```
socivai login                          # an API key from Settings, API and agents
socivai accounts_list
socivai drafts_list
socivai draft_create --json @draft.json
socivai media upload photo.jpg
socivai help post_create               # every flag of a command
```

A key is a workspace's, and does only what its scope allows: drafts (the default), schedule or publish. A test key
(`sv_test_…`) runs every check and every step and publishes nothing. Every write carries an `Idempotency-Key`, so a
retried call does its work once.

`socivai webhooks verify --secret whsec_… --signature "t=…,v1=…" --body-file body.json` checks a webhook's
`SociVai-Signature` the way your server should.

Environment: `SOCIVAI_API_KEY`, `SOCIVAI_API_URL`. The key is kept in your user config folder (`socivai/config.json`),
readable by you only.

## Licence

MIT, copyright (c) 2026 Snoke Labs, LLC. The SociVai name and logo aren't covered by the licence.
