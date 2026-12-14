# Task 2.7 — old targets and encrypted poll votes

**Partial, offline only. Gate A remains blocked.** Run
`make whatsmeow-admission-check` against disposable PostgreSQL. Neither probe
connects to WhatsApp or modifies retained mappings.

## Target evidence

[OpenWA deletion fixtures](https://github.com/veryshyjelly/OpenWA/blob/8292e89b90c1e7053a2cd8da293cb3c76db64549/src/engine/adapters/wwebjs-delete-message-id.spec.ts#L29-L49)
cover serialized IDs, bare IDs and a participant suffix for an incoming group
message. [The target probe](../../../internal/providers/whatsmeow/testdata/admission/legacy_target_test.go)
uses independently supplied account, chat, sender, direction, native ID and
original content. It compares exact aliases rather than splitting unknown
strings. The same bare ID appears in a phone DM, LID DM and group. Wrong
account, cross-chat, truncated group and ambiguous bare lookups fail closed.

Two synthetic devices of one account produce the expected reaction and revoke
keys and an own-message edit key. Quote context round-trips through protobuf.
These are construction checks, not proof of rendering, edit eligibility,
permission to revoke another author's post, or local-only deletion. Never
substitute revoke for a local deletion choice. A retained ID alone cannot
establish an ambiguous participant or reconstruct missing quoted content.
Actual retained-state coverage and old-message behavior remain unverified.

## Device boundary

[The poll probe](../../../internal/providers/whatsmeow/testdata/admission/poll_test.go)
uses the pinned SDK's group poll creation, secret ingestion, vote encryption
and decryption against its SQL store. It checks exact option bytes including
spaces, selection replacement and clearing. A phone-addressed author can be
looked up by LID only after the fixture supplies the mapping. A different
chat cannot reuse the key. Altered ciphertext fails authentication.

| Synthetic state | Result |
| --- | --- |
| Original device reopened after live-path secret ingestion | Decrypts the prior vote. |
| Same account, different device in the same schema | Building and decrypting votes fail with `ErrOriginalMessageSecretNotFound`. |
| [Historical import](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/message.go#L1038-L1099) with original options but no secret | Still cannot build a vote. |
| Import with the original `WebMessageInfo.messageSecret`, then reopen | Decrypts the old vote; the first device decrypts the replacement's new vote. |

The final row supplies synthetic evidence, not proof that a real phone
returns it. The [retained poll action](../../../internal/relay/native_types.go)
and frozen selection are not the original cryptographic secret. Do not invent
one, recreate a poll, reinterpret missing evidence as an empty vote, or mark a
vote delivered on that basis. No secret export or migration is implemented.

## Remaining gate

Verify an authorized old poll and a new control after device change, including
whether actual history supplies the original key, independent voter events and
server acceptance. Test old replies, edits, reactions and both deletion choices
on controlled posts only. Record redacted outcomes, never raw secrets. If the
required evidence is absent, retain the blocker and the existing provider.

### Isolated message lookup (3.3)

Migration 47 adds an account/chat-scoped stanza-to-retained-ID binding and
source lookup index. Compare exact aliases constructed from independently
known identities; never parse a retained key or alter an existing receipt.
`TestNativeKeyRetainsScopedSources` exercises scoped replay and collisions
against PostgreSQL. This does not recover missing poll secrets or prove live
compatibility. Missing author evidence can still require operator review.
