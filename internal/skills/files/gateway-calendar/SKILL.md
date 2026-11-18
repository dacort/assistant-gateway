---
name: gateway-calendar
description: Check the owner's Google Calendar through the private assistant gateway. Use when asked about schedule, availability, meetings, or what's coming up.
---

# Calendar through the gateway

Read-only access to the primary calendar of each connected Google account. Without
`account`, tools use the default account; `whoami` lists the others. Results carry
`account`; pass it to `get_event`. For "am I free" questions across work and personal,
check each account.

## Workflow

1. **List a tight window.** `list_events(start, end)` takes `YYYY-MM-DD` or
   RFC3339. Ask for today, this week, or the specific range the user named,
   not months at once. Results are compact: `id`, `summary`, `start`, `end`,
   `location`, `status`, `organizer`.
2. **Page if needed.** A `next_cursor` means more events; pass it as `cursor`
   with the same start and end.
3. **Open one event for detail.** `get_event(id)` adds the description,
   attendees and link. Only fetch details for events the answer depends on.

All-day events have date-only `start`/`end` (`2026-11-17`); timed events carry
an offset. Report times in the user's time zone.

For free/busy questions, see [references/AVAILABILITY.md](references/AVAILABILITY.md).
