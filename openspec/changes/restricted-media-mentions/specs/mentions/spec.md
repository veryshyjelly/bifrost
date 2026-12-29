## ADDED Requirements

### Requirement: Restricted native media mentions

The bridge SHALL substitute public bot links for native bot mentions in a frozen caption only after the matching Telegram send returns a definitive 400 `BOT_ACCESS_RESTRICTED` and the master verifies every saved bot ID and username in the original destination. Under the same job claim it SHALL retain the refused request unchanged as discarded and freeze the linked alternative with its own effect key and receipt.

#### Scenario: Native upload rejected because of a bot mention

- **WHEN** `sendPhoto`, `sendVideo`, `sendAnimation`, `sendAudio`, `sendVoice` or `sendDocument` definitively refuses a live or historical caption for restricted bot access and the master verifies the bot identities
- **THEN** the worker retains the upload kind, bytes, filename, caption text, entity ranges, unrelated entities, sender, destination, thread, reply and bot access settings
- **AND** only its confirmed linked receipt completes that part and records its mapping

#### Scenario: A document alternative has already been selected

- **WHEN** an operator retries a definitively failed job with a discarded native upload and Telegram definitively refuses the saved document caption for restricted bot access
- **THEN** the worker verifies the document's own mentions and freezes a distinct linked document effect without replaying the native upload, completed caption labels or earlier batch parts
- **AND** a separate caption label refused by `sendMessage` follows the text verification rule independently of the document

#### Scenario: Unsafe or ambiguous substitution

- **WHEN** verification fails, the refusal is for another operation, or the selected packet lacks a valid native bot mention
- **THEN** the restriction does not authorize substitution, a different upload or a change of sender
- **AND** rate limits retry the same saved request and unknown sends, including linked sends, require explicit review

#### Scenario: An unrelated media format refusal

- **WHEN** Telegram definitively refuses an otherwise eligible upload for a format reason
- **THEN** the existing original-document and overflow-label behavior remains available with its own keys and frozen bytes
