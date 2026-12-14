# Task 2.6 — expired attachment recovery

**Partial, offline only.** [The probe](../../../internal/providers/whatsmeow/testdata/admission/media_retry_test.go)
uses a synthetic incoming group image, an in-memory HTTP transport and a
simulated socket. No phone, real message, account credentials or Telegram
worker participate. Run `make whatsmeow-admission-check` with disposable
PostgreSQL for the whole suite.

## What the fixture establishes

- Missing keys, absent or excessive declared length, identical plaintext and
  ciphertext digests, and pre-cancellation stop before network activity. The
  [SDK download path](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/download.go#L221-L243)
  can treat equal digests as unencrypted; this fixture requires encryption.
- A synthetic HTTP 410 triggers one [re-upload request](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/mediaretry.go#L77-L137).
  The only socket frame observed is a `server-error` receipt to the device
  owner, not a read or view. The test checks group, participant, direction and
  ID, then decrypts the request using the original media key and ID. Successful
  writing is not a phone response. Cancellation while waiting returns no bytes
  and sends no replacement request.
- The synthetic event must match the original message scope. A malformed IV,
  tampering, mismatched inner stanza ID, negative result or unexpected path
  stops recovery. A valid response changes only a private copy's direct path.
  The second download must match the original length and digest. Corruption
  and excess bytes fail even without an HTTP content length. The fixture caps
  ciphertext before SDK buffering at 128 bytes of plaintext plus one padding
  block and the media MAC. This small bound is not a product limit.

## Still unverified

The key lives only in fixture memory. This is not a durable evidence store,
production path validator or event dispatcher. Real response field presence,
late/duplicate events, protected account/session-scoped lookup after restart,
streaming limits, cancellation during transfer, direct chats, Status and other
media types remain open. A phone missing the file is different from a phone
that has not answered. Neither a timeout nor an expired download proves absence.

With separate authorization, compare an expired test attachment with the phone
available and disconnected. Check sender-side read/view evidence, original
bytes and captions. Do not mark read, retry an ambiguous request automatically,
log keys or paths, or retain media just for this test. Keep the existing
[attachment and cleanup contract](../../../docs/HISTORY-ATTACHMENTS.md).
