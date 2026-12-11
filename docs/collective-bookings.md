# Collective invitations and recovery

For new collective bookings delivered by a Google or Microsoft calendar, the first required host is the organizer. That host creates one provider event, with the booker and required colleagues as required attendees and available optional colleagues as optional attendees. The event editor lets an authorized user reorder hosts and marks the organizer. Team rotation priorities do not change this order.

Each colleague remains an assigned Calnode participant for visibility and conflict checks. Calnode does not create a second organizer-owned event for each colleague. Everyone receives the organizer's conferencing link. A provider accepting an event does not establish that an email reached an inbox or that an attendee accepted it; application delivery logs distinguish those states.

## Availability

Each host uses their own schedule and its timezone. Another user's named schedule cannot replace their hours. Optional participants respect their working hours, calendar conflicts and declared leave.

A non-organizer on declared Calnode leave is excluded for the affected local dates. The organizer's leave blocks those dates. Ordinary busy calendar entries still block a required participant; they are not inferred to be vacation. Both optimized and regular availability use these rules. Custom-time offers also respect the organizer's declared leave.

On rescheduling, unavailable optional participants and colleagues on declared leave are removed from attendance. The organizer and other required participants remain mandatory. The provider attendee list is reconciled to the saved participants.

## Delivery and recovery

Calendar creation retains stable operation identities. Participant changes read the current provider event, use a version precondition and skip an already-applied attendee list. Time recovery reloads the latest booking inside a per-booking lock; an old callback cannot move the calendar back to its captured time. Google attendee changes preserve existing RSVP details.

Booking time/status changes queue their effects in the same database transaction. Rescheduling also replaces reminders within that transaction. Reminder jobs carry their expected meeting start, so a stale job is skipped.

Notification receipts are stored separately for each recipient and change. Confirmed sends are not replayed. SMTP cannot guarantee exactly-once delivery: if a send's result is uncertain, Calnode retains it for operator review instead of automatically sending another copy. A freshly authenticated operator can authorize a retry after checking the inbox; acknowledged recipients remain protected.

Calendar delivery failures, pending time updates and disconnected original providers stay visible under delivery health and scoped application logs. Recovery does not clear a failed operation merely because its original provider became unavailable.

## Existing bookings and cancellation copy

Migration 00108 preserves existing bookings' legacy calendar layout. It does not cancel or reissue those invitations. Calnode-delivered invitations and non-inviting calendar providers retain their existing delivery model.

The migration replaces only the known obsolete sentence promising an automatic replacement link. Its replacement identifies the booked host with `{Host}` and `{HostEmail}` and requires staff review before a replacement. Other custom copy is preserved. Both plain-text and HTML templates resolve the contact placeholders. Default cancellation emails for private or single-use bookings do not advertise a reusable booking URL.

## Verification boundary

Regression coverage uses disposable databases, local HTTP provider doubles and captured email. It checks required/optional native attendee roles, leave, rescheduling, lost provider responses, confirmation replay, uncertain email outcomes, migration compatibility and host-contact rendering. Browser tests cover organizer controls at mobile width in both themes. This does not substitute for a controlled post-deployment check of real provider delivery.

The Go vulnerability scan on 2026-12-11, using Go 1.26.12, reported zero reachable or imported-package vulnerabilities after the dependency updates. It listed one module-only standard-library advisory, GO-2026-7038, with no affected call path in this build; retain this finding when reviewing future toolchain updates.
