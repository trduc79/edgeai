# AGENTS.md

## Worktrees and Go tooling

- After creating a linked worktree, create a local `.tools` directory and make
  only its `.tools\go` a Windows directory junction to the main checkout's
  portable Go SDK before running Go:

  ```powershell
  New-Item -ItemType Directory -Force <worktree>\.tools
  New-Item -ItemType Junction -Path <worktree>\.tools\go -Target <main-checkout>\.tools\go
  ```

  This reuses the toolchain without sharing caches: the worktree keeps separate
  `.tools\gopath`, `.tools\gocache`, and `.tools\go.env`. The SDK target must
  already exist, and the worktree must not already have `.tools\go`.
