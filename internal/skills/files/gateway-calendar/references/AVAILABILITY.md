# Answering availability questions

1. `list_events` for the whole window the user asked about (for "next week",
   Monday 00:00 to Sunday 23:59 in the user's time zone).
2. Ignore events with `status: cancelled`. Treat all-day events as busy only if
   their summary suggests it (travel, OOO, vacation); holidays and birthdays
   usually aren't blocking.
3. Merge overlapping events, then report gaps within working hours (assume
   09:00 to 18:00 local unless told otherwise).
4. Give two or three concrete options rather than the whole free list.

You can't see other people's calendars or create events; the gateway is
read-only. Offer to draft a message proposing the times instead.
