#!/usr/bin/env bash
# TPM entry point. Status counter: add '#(paneboard status)' to status-right yourself.

key=$(tmux show-option -gqv @paneboard-key)
key=${key:-M-a}

if command -v paneboard >/dev/null 2>&1; then
	tmux bind-key -n "$key" display-popup -E -w 95% -h 90% paneboard ui
else
	tmux display-message "paneboard: binary not found in PATH, see https://github.com/c0rwin/paneboard#install"
fi
