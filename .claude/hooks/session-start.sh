#!/bin/sh
# SessionStart hook - orient the agent, and sync main when (and only when) that
# is safe: already on main, with a clean tree. Syncing is `make start-task`, the
# same pre-flight a human runs, so the two cannot drift.
#
# start-task ends in `git checkout main`, so running it from a clean feature
# branch would silently yank you off it. On any branch but main the hook reports
# where you are and touches nothing.
#
# GitHub access is checked on every start, whatever the branch: a push that
# fails mid-task on a missing SSH key costs more than a second at startup.
# BatchMode keeps ssh from waiting on a passphrase prompt nobody can answer.
#
# Emits JSON on stdout: additionalContext goes into the agent's context,
# systemMessage is shown to the human. Never fails the session - worst case it
# prints nothing.
set -eu

cd "${CLAUDE_PROJECT_DIR:-.}" || exit 0
command -v jq >/dev/null 2>&1 || exit 0

nossh=""
if ! GIT_SSH_COMMAND="ssh -o BatchMode=yes -o ConnectTimeout=5" \
  git ls-remote origin HEAD >/dev/null 2>&1; then
  nossh="! No GitHub SSH access - run: ssh-add --apple-load-keychain"
fi

emit() { # emit <additionalContext> [systemMessage]
  sm="${2:-}"
  if [ -n "$nossh" ]; then
    sm="${sm:+$sm  }$nossh"
  fi
  if [ -n "$sm" ]; then
    jq -n --arg ac "$1" --arg sm "$sm" \
      '{hookSpecificOutput:{hookEventName:"SessionStart",additionalContext:$ac},systemMessage:$sm}'
  else
    jq -n --arg ac "$1" \
      '{hookSpecificOutput:{hookEventName:"SessionStart",additionalContext:$ac}}'
  fi
  exit 0
}

branch=$(git branch --show-current 2>/dev/null || echo "")
[ -n "$branch" ] || exit 0
dirty=$(git status --porcelain 2>/dev/null | grep -c . || true)

if [ "$dirty" -gt 0 ]; then
  emit "On branch '$branch', working tree dirty ($dirty change(s)) - start-task skipped." \
    "! Working tree dirty ($dirty change(s)) on '$branch' - commit, stash, or clean before syncing."
fi

if [ "$branch" != "main" ]; then
  emit "On feature branch '$branch', clean tree @ $(git rev-parse --short HEAD). Left alone - start-task only syncs when you are on main."
fi

if output=$(make start-task 2>&1); then
  emit "start-task: $output"
else
  emit "start-task FAILED: $output" "! start-task failed - the repo needs attention before proceeding: $output"
fi
