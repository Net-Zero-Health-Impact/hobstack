# HobStack: Claude Code installed from the app

Date: 2026-11-05
Status: requested by the user after the first start on Windows ("can we do the steps automatically too?"): claude.exe was in
%USERPROFILE%\.local\bin, but not in PATH, and HobStack exited with an error.

## The decision

- HobStack starts even without Claude Code. claudecli.Find looks in PATH, ~/.local/bin, ~/.claude/local, npm global
  (%APPDATA%\npm\claude.cmd; /opt/homebrew/bin, /usr/local/bin, ~/.npm-global/bin). Without it: team.Hold (a counter,
  shared with the update) until it finds it; runner.SetClaude sets it after the install; Start / Check / AuthStatus return
  runner.ErrNoClaude while it is missing.
- A start page (claude-setup.js, over the app) when claude is missing or not logged in, with three steps:
  1. Install Claude Code: the official installer, only on click, with the command shown beforehand and live output
     (Windows: `powershell -ExecutionPolicy Bypass -Command "irm https://claude.ai/install.ps1 | iex"`, elsewhere
     `curl -fsSL https://claude.ai/install.sh | bash`; 10 min, last 300 lines, no ANSI colors);
     "I installed it, check again" searches again.
  2. Add to PATH (optional, only for the terminal; HobStack runs claude through the absolute path): Windows = the user
     PATH (HKCU) through [Environment]::SetEnvironmentVariable, at the end, the rest untouched (it notifies Windows);
     macOS / Linux = a line `export PATH="$HOME/.local/bin:$PATH"` in ~/.zshrc (bash: ~/.bash_profile on macOS,
     ~/.bashrc on Linux). "In PATH" = the process PATH or the saved one (registry / the shell file).
  3. Log in: opens a terminal with `claude auth login` (Windows Start-Process, macOS Terminal through osascript,
     Linux the first emulator found); the page checks `claude auth status` every 3 s.
  "Continue without logging in" (sessionStorage) for those who only use accounts with a token per project.
- API: GET /api/claude, POST /api/claude/install | check | path | login.

## Out of scope

Install without a click, updating Claude Code (claude does it itself), Claude Desktop as a source (its package is internal).
