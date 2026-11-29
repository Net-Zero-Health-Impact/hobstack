#!/bin/sh
# fake claude for tests: writes stream-json lines depending on FAKE_MODE.
# `claude auth status --json`: the machine's fake login
if [ "$1" = "auth" ]; then
  echo '{"loggedIn":true,"authMethod":"claude.ai","email":"me@example.com","subscriptionType":"max"}'
  exit 0
fi
case "$FAKE_MODE" in
slow)
  echo '{"type":"system","subtype":"init","session_id":"sess-slow"}'
  sleep 30
  ;;
budget)
  echo '{"type":"system","subtype":"init","session_id":"sess-b"}'
  echo '{"type":"result","subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":1.2,"errors":["Reached maximum budget ($1)"],"result":null,"session_id":"sess-b"}'
  ;;
notlogged)
  echo '{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login","total_cost_usd":0,"session_id":"s"}'
  ;;
lingers)
  # the result arrives, but the process does not exit (like claude -p with a server started in the background)
  echo '{"type":"system","subtype":"init","session_id":"sess-l"}'
  echo '{"type":"result","subtype":"success","is_error":false,"result":"server started","total_cost_usd":0.1,"session_id":"sess-l"}'
  sleep 60
  ;;
crash)
  echo "boom" >&2
  exit 3
  ;;
env)
  # show which account the process would use (the tests for Spec.Env)
  echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"token=$CLAUDE_CODE_OAUTH_TOKEN key=$ANTHROPIC_API_KEY\",\"total_cost_usd\":0,\"session_id\":\"s\"}"
  ;;
*)
  echo '{"type":"system","subtype":"init","session_id":"sess-1"}'
  echo "un avertisment" >&2
  echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"gata: $*\",\"total_cost_usd\":0.25,\"session_id\":\"sess-1\"}"
  ;;
esac
