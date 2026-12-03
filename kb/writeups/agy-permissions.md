# Antigravity CLI (`agy`) permissions and hands-free approvals

On a trusted lab machine you own (such as `nickstradlab`), approving every
subagent tool call or shell command with `Ctrl + K` quickly becomes friction —
especially when commands include leading environment variables like
`CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./...` that do not match a
narrow `command(go)` allowlist rule.

## Precedence rules

Antigravity evaluates permission rules in strict priority order:

```text
Deny > Ask > Allow
```

If a rule exists in **Ask** (e.g. `command(*)`), it overrides any matching rule
in **Allow**. Rules are formatted as `action(target)` (for example,
`command(git)`, `command(go)`, or `command(*)`).

## Option 1: Change mode live inside a running session

Press **`Shift + Tab`** to cycle execution mode without restarting:

- `default` — asks before sensitive operations outside the sandbox
- `accept-edits` — auto-approves file writes and edits
- `auto` — auto-approves safe, reversible commands as well as edits (where supported)
- `plan` — planning mode

When a subagent does pause for confirmation:
- **`Ctrl + K`** fast-approves the pending subagent action without leaving the main pane.
- **`Alt + J`** jumps straight to the waiting subagent.

## Option 2: Add allowlist rules live with `/permissions`

1. Type `/permissions` in the prompt box and press Enter.
2. Select a scope: **Project** (active workspace only), **Shared**, or **Global**.
3. Switch to the **allow** tab (`←`/`→` or `Tab`) and press **`A`** to add a rule:
   - Targeted rules: `command(go)`, `command(git)`, `command(sstate)`
   - Full command allowlist for a trusted project/box: `command(*)`
4. Check the **ask** tab to confirm no conflicting `command(*)` rule overrides the allowlist.
5. Press `Esc` to exit. Rules persist in `~/.gemini/antigravity-cli/settings.json`.

## Option 3: Launch or resume completely hands-free

Start a new session or resume an existing conversation with zero prompts:

```sh
# Safer auto mode
agy --mode auto --conversation <conversation-id>

# Zero prompts (trusted lab box only)
agy --dangerously-skip-permissions --conversation <conversation-id>
```

## Notes and limits

- Use `command(*)` or `--dangerously-skip-permissions` only on machines you own
  and control; prefer **Project** scope over **Global** when possible.
- Never store credentials in allowlist rules or `settings.json`; keep secrets in
  Infisical and inject via `lab-secrets run --`.
