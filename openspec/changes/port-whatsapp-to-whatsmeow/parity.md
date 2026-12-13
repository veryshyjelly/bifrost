# WhatsApp provider reference cases

Baseline: Bifrost `1dfab0e` (OpenWA SDK v0.11.1, go-telegram/bot v1.28.0).
The [contract index](../../traceability.md) and active changes govern behavior.
These are synthetic observations of the Go bridge, not recipient observations
or proof that whatsmeow can reproduce them. **No candidate case has passed yet.**

## Frozen examples

Run [TestOpenWAProviderParity](../../../internal/postgres/provider_parity_test.go)
with `BIFROST_TEST_DATABASE_URL` set to a disposable PostgreSQL database:

```sh
go test -race -count=1 -v ./internal/postgres -run '^TestOpenWAProviderParity$'
```

A skip is not a pass. Each signed input goes through admission, PostgreSQL and
the worker with the runtime's native incoming handler and local HTTP doubles.
Every case expects one `wa` job on `wa:123@g.us`, no second admission on
redelivery, no read receipt, no new topic and no reverse send or media fetch.

| Input | Journal after dispatch | Telegram request observed |
| --- | --- | --- |
| Group mention, `message-1` | `ow:incoming-1` done, `ow:incoming-1:native:packet:0` done, receipt 2001 | One master send to -200: `Bob: 😀 Hi @Alice`. Bold linked sender, native mention at UTF-16 offset 11. |
| Same input in a fresh schema, response lost | Same job and packet uncertain, no message ID | Identical request once; actual delivery unknown, no fallback. |
| Muted own message, `message-2` | `ow:outgoing-1` done, no effect | Nothing sent; no self lookup. |

Compare native events against these outcomes, not against invented OpenWA
webhooks. Preserve legacy keys for retained work. For new work compare scoped
source identity, ordering, packet content, destination and receipt semantics;
a native ID need not be a literal OpenWA transport key.

## Coverage and missing evidence

Representative Go tests are named below (in `internal/postgres` unless noted).
The last column is work still required, not a waiver or an assertion that the
existing fixture exercises a native device. Task numbers refer to [tasks](tasks.md).

| Capability | Reference test | Missing evidence |
| --- | --- | --- |
| Identity and mentions | `TestIdentityEvidenceIsFencedImmutableAndAccountScoped`, `TestHistoryRestrictedBotMentionKeepsFrozenTextAndSeparateFallbackReceipt` | 3.3, 4.2: device alias changes, cross-provider quotes and unchanged verified-link fallback. |
| Routing and topics | `TestDispatcherCreatesGroupInboxUsingNativeGroupName`, `TestNativeRepairUnknownTopicCreationRetainsGuard` | 4.3, 5.3: native roster and name lookup, preserved route generations and guards. |
| Text and media | `TestAuthenticatedNativeEventsRelayThroughDispatcherAndSuppressEcho`, `TestNativeOutgoingAttachmentRetryFreezesFileAndSeparatesReadReceipt` | 2.6, 4.1–4.6: phone re-upload, captions, bounds, recipient rendering and passive delivery. |
| Ingress and delivery | `TestIngressCommitsBeforeAcknowledgementAndDeduplicatesAfterReopen`, `TestOpenWAProviderParity` | 2.2–2.3, 3.4: count actual socket writes, crash around ACK and replay across reconnect. |
| Managed bots and menus | `TestManagedBotUnknownCloudLogoutBlocksLocalMigration`, `TestMenuRejectsUnmigratedAndWrongNativeIdentityAndFencesStaleWrites` | 5.1: resume restricted bootstrap without changing credentials or migration eligibility. |
| History and retained state | `TestHistoryFetchFreezesCompleteOrderedBatchAndReusesIt`, `TestHistorySkipDoesNotAdoptUnknownNativeSendAndReleasesLiveHold` | 2.4, 4.9: missing anchors, complete ordered pages through 2,000, no adoption of unknown sends. |
| Metadata and scheduling | `TestMetadataTextRetryFreezesValuesAndResumesAfterConfirmedPart`, `TestPictureMissingPostUploadIDDoesNotInventCacheOrResend`, `TestMetadataCronRosterHashTracksRolesAndVerifiedAliases` | 4.3: replay staged native reads, permissions and partial work across restart. |
| Status | `TestStatusArchiveRefreshWebhookRaceSendsOneCopy`, `TestStatusControlsMuteAliasesPersistSkipAndNeverMuteChat` | 2.5, 4.10: compare missed posts after disconnect without views or resurrecting skipped posts. |
| Edits, reactions, polls, deletion | `TestMappedEditCaptionClearingUsesProviderAndRefusalNoticeIsIndependent`, `TestReactionUnsupportedNativeUpdateQueuesAttributedIndependentNotice`, `TestPollChoicesSerializeTogglesAndFreezeExactNativeOptionTexts`, `internal/providers/openwa.TestNativeSourceDeleteUsesExplicitEveryoneAndExactTarget` | 2.7, 4.7–4.8: old keys, edit ordering, poll secrets and original targets. |
| Recovery and retirement | `TestTopicReviewNeverRewritesConfirmedTopicReceipt`, `TestRetirementWaitsForFrozenRelayAndBlocksNewPlansAfterReservation` | 5.3: interrupted provider transition and forward reconciliation without replay. |
| Composition | `TestRuntimeLeaseExcludesSecondOwnerAndReleasesItsSession`, `cmd/bifrost.TestRuntimeLifecycleBuffersIngressRechecksOnRestartAndStopsOnLostOwnership` | 3.1–3.2, 5.1: generation fencing, device schema, stop and reconnect under lease loss. |

## Active changes beyond the capability index

| Change | Reference evidence | Still to verify |
| --- | --- | --- |
| `add-kubernetes-host` | `deploy/helm/chart_test.py`, `deploy/transfer/transfer_assets_test.py` | 5.2–5.3: render offline/native profiles and rehearse a single-writer restore. |
| `allow-explicit-bridge-bind` | `internal/config.TestLoadExplicitBindIPAndDefaultListener` | 5.1: unchanged bind and ingress when the gateway is absent. |
| `build-arm64-on-github` | `.github/workflows/ci.yml` candidate job, not a deployment test | 5.4: verify actual ARM64 build/import and matched resource measurements. |
| `cache-sticker-conversions` | `internal/attachments.TestStickerCachePersistsAndSeparatesSourceTargetAndRevision` | 4.6: run real conversions and verify receiver rendering. |
| `expire-delivered-media` | `TestDeliveredMediaRequiresAllReferences` | 4.4: protect unresolved bytes, expire eligible bytes without losing recovery evidence. |
| `pause-for-release` | `cmd/bifrost.TestReleasePauseExpiresWithoutConsumingLeases` | 5.1: exercise native callbacks across bounded pause. |
| `retire-completed-importer` | `TestRetainedActivationAndDeduplicationRemainFenced` | 5.3: retain old state and keys without restoring import tooling. |
| `retire-stale-notices` | `TestRetireUncertainNoticesScope` | 5.1: native unknown relays never qualify as stale informational notices. |
| `wait-for-openwa` | `cmd/bifrost.TestWaitForSessionColdBoot` | 5.1: default wait unchanged, native downtime buffers without starting OpenWA. |

This change's own six specification deltas are tracked in the [design](design.md)
and implementation tasks. Gate A needs independent fault and device evidence;
Gate B additionally needs the full release comparison, not just this matrix.
