## ADDED Requirements

### Requirement: Native replies to captionless sources

The native sender SHALL preserve the original stanza and participant when replying to a unique account- and chat-bound captionless native attachment, location or poll. It SHALL verify the original native job and session, use typed content without media credentials, and retain existing text quote and send-key behavior.

#### Scenario: Reply to a captionless photo

- **WHEN** a Telegram reply resolves to a retained native photo with no caption
- **THEN** the WhatsApp packet quotes the original image with its verified participant and stanza without downloading the original or fabricating text

#### Scenario: Insufficient quote evidence

- **WHEN** a bodyless source has conflicting, missing, unsupported or foreign native evidence
- **THEN** no send is attempted and the quote is not silently removed
