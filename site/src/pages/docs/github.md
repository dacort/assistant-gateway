---
layout: ../../layouts/Doc.astro
title: GitHub token
lede: GitHub tools use a fine-grained personal access token with read-only permissions. Each user pastes their own.
---

## Create the token

Open [New fine-grained token](https://github.com/settings/personal-access-tokens/new).

- **Expiration:** your call. When it expires, GitHub tools fail until you save a new one.
- **Repository access:** all repositories, or only the ones assistants should read.
- **Permissions → Repositories**, all **Read-only**:
  - Contents
  - Issues
  - Pull requests
  - Metadata (selected automatically)

Leave everything else at "No access".

## Save it

**Home → Connections → GitHub**, paste the token, **Save token**. It's sealed with
`GATEWAY_ENCRYPTION_KEY`, the same way Google tokens are, and never shown again.

The owner can instead set `GITHUB_TOKEN` as a secret. That token is the owner's only;
household members never read the owner's repos through it. A token saved on the page
takes precedence.

## Limit which owners are visible

`github_owners` in `policy.yaml` restricts every GitHub tool to repos under those users or
organizations, whatever the token can reach:

```yaml
profiles:
  default:
    github_owners: [yourname, your-org]
```

A GitHub App (install once, nothing to paste) is planned to replace personal tokens.
