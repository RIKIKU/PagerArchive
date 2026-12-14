# ADR 0064: Hardening after the December 2026 review

## Status

Status: Proposed (the implementer's calls, 2026-12-14), for the owner's review on the pull request. The owner approved fixing four low-severity findings of the security review of 2026-12-14 on that day. SPEC.md R19c, R35m, R40c and R62b; A187-A190. No migration, no new route and no change to the PowerShell module; a release with it is a patch.

## Context

The review found four things a fix should close, each needing something already hard to get (a receiving client's API key, a former admin's saved credential, an admin's restore after a rule change, or a shared computer after someone signed out):

1. A near duplicate (R19a, ADR 0050) can replace a message's text, and a client chooses its own receive time. So a client's key could rewrite any stored message.
2. A service account (R62a, ADR 0048) reads as an admin on its owner's behalf, but nothing checked its owner after it was made: deactivating or demoting the owner on their own left it working until its credential expired.
3. Restoring a page from the noise quarantine (R35i, ADR 0056) put back parsed fields from before the redaction rules changed, and retroactive redaction never looked at it again (P1).
4. After signing out, the browser's Back could bring back the previous person's page whole from its back/forward cache.

## Decisions

### 1. A client's copy replaces only a message the server stored moments ago (R19c)

R19a lets a better copy replace a message's text, and chooses the message by the copy's receive time, which the client sends. So a better copy could be matched to a message stored long ago, and change it: its text, its parsed fields, its events and the integrations told of it. A truncated copy is near any text it starts, so "better" is easy to meet.

The receive time can't bound this, because it's the client's. The server's own clock can: `messages.created_at`, when the server stored the message. A client's copy may replace a message's text only while `created_at` is no more than **1 minute** before the server's `now()` (the database's clock, which wrote `created_at`): R19's 10 seconds between copies, and time for the later copy to arrive through a retry or two. A copy that would otherwise replace an older message's text is kept as its client's copy with its own text, as R19a keeps any copy that doesn't win ("the first stored"), and the message is left as it was. The ingest log line says `late`.

Options considered:

- **Bound the receive time** (a copy no more than a minute behind the server's clock may swap). Refused: a client whose clock is behind could never swap, and two receivers that both buffered through an outage (R15) and come back together couldn't put right a truncated copy stored a second before, though both copies are new to the server.
- **Cap how much longer the longer copy may be.** Refused: a truncated copy can be any length, and R19a's rule for it is the owner's ("B + the message with the most bytes wins"). Within the minute, a key holder could post the same text as a page of its own anyway, which a client's key has always been able to do, so a cap would buy nothing there.
- **Stop the longer copy winning at all.** Refused for the same reason: the truncated first copy is the case the rule is for, and it stays working inside the minute.

What's given up: a receiver whose better copy reaches the server more than a minute after the first copy was stored (a long outage of that receiver alone) no longer puts the message right; its copy is still kept, and shown on the message (R19a). An import runs from the server's shell (R83a) and merges as ADR 0050 says.

## Consequences

- Production needs nothing at an upgrade: no migration, setting or step.
- A receiver's better copy that reaches the server more than a minute after the first copy was stored no longer changes the message; it's kept, and shown on it.
