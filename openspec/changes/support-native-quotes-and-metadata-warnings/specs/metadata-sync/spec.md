## ADDED Requirements

### Requirement: Unavailable native contact metadata

For an authenticated native generation a definitive contact miss after verified SDK lookup SHALL produce a target warning, not an invented profile. Profile-picture access refusal SHALL be a warning, absence SHALL retain the unavailable outcome, and transient provider read failures SHALL follow the bounded metadata retry policy. Local storage, session and uncertain upload failures SHALL remain protected.

#### Scenario: Missing device contact

- **WHEN** the paired device has no contact and no usable mapped record
- **THEN** retain existing bindings and names, record a warning, and do not derive a number from the LID

#### Scenario: Picture read fails after text sync

- **WHEN** a native picture read is refused or exhausts the provider retry budget
- **THEN** preserve the completed text stage, report a warning rather than full success, and do not claim an upload or refresh the picture cache
