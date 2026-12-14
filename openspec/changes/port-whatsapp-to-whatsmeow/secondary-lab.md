# Secondary WhatsApp lab (Gate A only)

This [manual console](../../../internal/providers/whatsmeow/testdata/lab) is
not part of `bifrost`, Compose or Helm. No pairing, schema upgrades, Telegram,
contact sends, edits, revocations, votes, read/view commands or provider switch.
Do not use the production identity or run a second provider for the test account.
Building or merging the console does not authorize a live experiment.

## Offline checks

```
make whatsmeow-lab
make whatsmeow-lab-check
```

The first command builds `bin/whatsmeow-lab` only. The second requires
`BIFROST_TEST_DATABASE_URL` pointing at **disposable PostgreSQL**, never the
paired database. It runs the isolated SDK admission fixtures including
[Status recovery](status-recovery.md), [encrypted attachment retry](media-retry.md)
and [poll compatibility](legacy-polls.md), followed by console tests under
the race detector. The console tests are also explicitly included in `make
check` because Go skips `testdata` during normal package discovery. None of
these tests connects to WhatsApp. Repeat after SDK updates; investigate
version drift rather than automatically upgrading retained device storage.

## Manual sessions

Use the **existing** isolated secondary lab store. Its operator must start
its PostgreSQL instance privately with no TCP listener. Use the absolute,
canonical, owner-only directory containing its Unix socket, not its data
directory. Clear `PG*` environment settings first. The CLI accepts no DSN,
uses `device` on `lifecycle`, port 5432, and does not load bridge settings.
It requires schema version 16, exactly one device, and the saved `probe`
fingerprint over its JID, identity and noise public keys. A mismatch is a
stop condition, not permission to recreate the fingerprint or pair again.

```
bin/whatsmeow-lab "$LAB_SOCKET_DIR" check
bin/whatsmeow-lab "$LAB_SOCKET_DIR" observe
bin/whatsmeow-lab "$LAB_SOCKET_DIR" history
bin/whatsmeow-lab "$LAB_SOCKET_DIR" history-delayed
bin/whatsmeow-lab "$LAB_SOCKET_DIR" history-offline
```

- `check` checks the store and lock without WhatsApp access.
- `observe` requires typed confirmation and reports aggregate event counts
  every 30 seconds. Stop with Ctrl-C, verify exit, then start another separately
  approved session for a controlled reconnect. Each invocation creates a fresh
  client. A Status notification count is not proof of complete listing; poll
  and media event counts do not prove vote or file recovery. No automatic
  history download or deliberate attachment re-upload in this mode.
- `history` needs specific authorization for **one** phone request. Keep stderr
  private: it displays fresh markers. From a consenting test contact send them
  as three separate incoming direct messages five seconds apart. Never use a
  production conversation. The listener requires one chat, distinct IDs and
  strictly increasing timestamps. It uses the third marker's live address and
  requests up to 50 predecessors; it reports address class and alias availability
  without trying a second address. Only an own-sender `ON_DEMAND` notification
  matching the request can trigger download. A 2 MiB compressed and expanded
  limit applies per reply. After acknowledgement, the lab waits one fixed
  three-minute window, not three minutes per reply. It inspects at most eight
  matching notifications (chunk indices 0–7) and 51 distinct rows, allowing
  for a possible inclusive anchor. `elapsed_ms` is processing time relative to
  acknowledgement, not a server timestamp. Byte-identical expanded chunks
  and repeated identical rows count once. Conflicting evidence, gaps starting
  at zero, overflow or ownership loss prevent a positive result.

  Compare the first two `exact` flags (ID, text, time and inbound direction on
  the same row). `before_first` counts rows before the first marker second;
  `marker_window` counts from that second up to but not including the anchor
  second. `anchor_second`, `newer` and `undated` cover the rest. These counts
  describe the observed rows only. `page-inspected` does **not** establish
  complete pagination. No retry on uncertainty, timeout or mismatch. Review before
  another run; the lab does not journal outstanding requests across invocations.

- `history-delayed` requires its own confirmation. It uses three **fresh**
  markers and waits five minutes after collecting them before asking for 50
  predecessors of the third marker. It does not send an immediate request first
  or persist the anchor. Send the markers within the first six minutes so the
  delay, send timeout and three-minute response window fit. Cancellation, loss
  of ownership or insufficient time before the wait prevents the send.
  Compare against earlier immediate runs as a timing diagnostic, not a paired
  comparison of the same historical anchor. A positive result alone cannot
  establish why another request omitted rows or prove complete retrieval.

- `history-offline` tests a disconnected **linked client**, not a phone
  without internet. Keep the secondary phone online. Under separate approval,
  confirm preparation and keep this process running. The private console shows
  three fresh markers before creating a WhatsApp client. Send those markers
  from the authorized test sender five seconds apart. The lab cannot verify
  gateway receipts: check all three externally, wait at least two more seconds,
  then enter the fresh connection challenge. If any send is uncertain, stop
  without retrying or confirming. No marker send is built into the lab.

  On connection the lab accepts only qualifying direct events timestamped
  within the preparation window and strictly before the confirmation second.
  Require all three ordered markers and `OfflineSyncCompleted` within 90 seconds
  after connection before requesting history once. Missing evidence, including
  clock skew or missing completion, is inconclusive. The preview and completion
  flags describe the session, not the delivery path of any individual message.
  Compare the three live observations against the same bounded history window
  as `history`; neither overlap nor absence proves the whole batch contiguous.

All live sessions have a 15-minute outer deadline, no automatic reconnect,
and an exclusive PostgreSQL session lock shared with the previous probes.
The watchdog cancels on lease query failure or saved fingerprint drift. This
is a lab guard, not production fencing. A live connection can still acknowledge
transport delivery and update SDK device state, including message secrets.
Keep the database private. Save only reviewed redacted stdout, not console
prompts, environment, SDK state or message data. Stop the private database
when finished; preserve the store and do not log out.
