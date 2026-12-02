# CycleDock MCP tool reference

## Read

### list_projects
Lists Projects in the authenticated Workspace. Project is the board.

### list_cards
Lists Cards with Project state, Ongoing health, `current_attempt_status` and `pending_turn_count`.

### get_card
Returns one Card plus durable Timeline, `pending_turns`, `current_attempt` and `attempt_history`. Raw model/tool traces and chain-of-thought are not product Timeline data.

## Schedule management

### list_schedules
Returns the recurring rules for one Ongoing Card, including next_trigger_at, enabled and last_triggered_at.

### create_schedule
Creates an enabled schedule with card_id and rule (frequency daily/weekly/monthly; hour, minute, IANA timezone; day_of_week for weekly, day_of_month for monthly). List first to avoid duplicates; create is not retry-idempotent.

### update_schedule
Pass card_id, schedule_id, the full rule, and enabled; set enabled=false to pause without deleting history. Read the rule from list_schedules before changing it.

### delete_schedule
Removes a schedule from an Ongoing Card: deletes permanently when there is no Schedule Turn history, or soft-archives (disables and hides while preserving historical Turns) when Turn history exists.

## Card writes

### create_discussion
Creates a new Discussion in a Project. Requires stable `idempotency_key`.

### generate_work
Creates one Todo or Ongoing Card from an active Discussion. `kind` is the agent's semantic classification. Todo/Ongoing cannot generate more Cards. Requires stable `idempotency_key`.

### update_card
Updates title and/or description only.

### move_card
For agents, Todo targets are `todo` and `working`. Review requires `confirm_card`; Done requires a human.

### add_comment
Adds durable context only. It does not create a Turn.

### create_turn
Creates a durable Comment Event + queued Turn on the same Card. It does not interrupt current work or silently claim. Requires stable `idempotency_key`.

## Attempt lifecycle

### claim_attempt
Card-scoped atomic claim. Starts the oldest pending Turn for that Card. Retry by the same OAuth Source reuses its current Attempt; another Source receives conflict.

### heartbeat_attempt
Extends the lease of a running Attempt owned by this Source. No Timeline Event is written.

### reply_message
Publishes one user-visible bubble for the owned Attempt. Required: `attempt_id`, `type` (`text`, `attachment`, `choice`), `idempotency_key`, and `end_turn`. Text requires `content`; attachment uses HTTPS `url` with optional `alt`; text/attachment may include `images` (HTTPS URLs); choice requires `widget.question` and 2–8 `widget.options` of `{value,label}`, plus `end_turn=true`. Every call is a distinct durable bubble. A terminal text or attachment ends the Attempt; terminal choice enters `waiting_human` and resumes after Human reply.

### check_in
Writes `healthy` / `warning` / `critical` for an active Ongoing Card. Pass `attempt_id` when reporting through the owned current Attempt, or omit `attempt_id` and pass `card_id` to record a standalone external check-in directly without creating a Turn (if both are provided, `card_id` must match the Attempt's Card). Keep `content` concise (1–2 sentences of key takeaways) and require a stable `idempotency_key`.

### finish_attempt
Outcomes:

- `completed`: status-only completion. No result field or Timeline bubble; send user-visible content with `reply_message`.
- `failed`: failure summary.
- `waiting_human`: stage + summary, then stop and wait.

Repeating the same owned lifecycle transition is idempotent. Superseded, terminal, or foreign-owned Attempts reject further writes.

## Review

### confirm_card
Confirms a Working Todo Card. Requires `idempotency_key`. When required confirmations are reached, CycleDock moves it to Review. Review → Done remains Human-only.

## Removed legacy tools

The pre-release Trigger/Run protocol is not supported. Do not use:

- `create_followup`
- `claim_work`
- `heartbeat_run`
- `finish_run`
