package whatsmeow

import (
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The SDK descriptor test requires an explicit decision on each schema change.
// This is a routing policy, not authorization: source and payload validation
// still belong to the native parsers. Unknown wire fields never become holds.
type fieldRole uint8

const (
	roleUnclassified fieldRole = iota
	roleMetadata
	roleControl
	roleWrapper
	roleApplication
	roleMutation
	roleEncrypted
	roleUnsupported
)

var messageFields = map[protoreflect.Name]fieldRole{
	"messageContextInfo":                         roleMetadata,
	"senderKeyDistributionMessage":               roleControl,
	"protocolMessage":                            roleControl,
	"fastRatchetKeySenderKeyDistributionMessage": roleControl,
	"deviceSentMessage":                          roleControl,
	"stickerSyncRmrMessage":                      roleControl,
	"messageHistoryBundle":                       roleControl,
	"secretEncryptedMessage":                     roleEncrypted,
	"messageHistoryNotice":                       roleControl,
	"groupRootKeyShare":                          roleControl,
	"rootSecretDistributeMessage":                roleControl,
	"botPlatformRegistrationSuccessMessage":      roleControl,
	"acp2SettingMessage":                         roleControl,
	"viewOnceMessage":                            roleWrapper,
	"ephemeralMessage":                           roleWrapper,
	"documentWithCaptionMessage":                 roleWrapper,
	"viewOnceMessageV2":                          roleWrapper,
	"editedMessage":                              roleWrapper,
	"viewOnceMessageV2Extension":                 roleWrapper,
	"conversation":                               roleApplication,
	"imageMessage":                               roleApplication,
	"contactMessage":                             roleApplication,
	"locationMessage":                            roleApplication,
	"extendedTextMessage":                        roleApplication,
	"documentMessage":                            roleApplication,
	"audioMessage":                               roleApplication,
	"videoMessage":                               roleApplication,
	"stickerMessage":                             roleApplication,
	"pollCreationMessage":                        roleApplication,
	"pollCreationMessageV2":                      roleApplication,
	"pollCreationMessageV3":                      roleApplication,
	"pollCreationMessageV5":                      roleApplication,
	"pollCreationMessageV6":                      roleApplication,
	"reactionMessage":                            roleMutation,
	"pollUpdateMessage":                          roleMutation,
	"call":                                       roleUnsupported,
	"chat":                                       roleUnsupported,
	"contactsArrayMessage":                       roleUnsupported,
	"highlyStructuredMessage":                    roleUnsupported,
	"sendPaymentMessage":                         roleUnsupported,
	"liveLocationMessage":                        roleUnsupported,
	"requestPaymentMessage":                      roleUnsupported,
	"declinePaymentRequestMessage":               roleUnsupported,
	"cancelPaymentRequestMessage":                roleUnsupported,
	"templateMessage":                            roleUnsupported,
	"groupInviteMessage":                         roleUnsupported,
	"templateButtonReplyMessage":                 roleUnsupported,
	"productMessage":                             roleUnsupported,
	"listMessage":                                roleUnsupported,
	"orderMessage":                               roleUnsupported,
	"listResponseMessage":                        roleUnsupported,
	"invoiceMessage":                             roleUnsupported,
	"buttonsMessage":                             roleUnsupported,
	"buttonsResponseMessage":                     roleUnsupported,
	"paymentInviteMessage":                       roleUnsupported,
	"interactiveMessage":                         roleUnsupported,
	"interactiveResponseMessage":                 roleUnsupported,
	"keepInChatMessage":                          roleUnsupported,
	"requestPhoneNumberMessage":                  roleUnsupported,
	"encReactionMessage":                         roleUnsupported,
	"scheduledCallCreationMessage":               roleUnsupported,
	"groupMentionedMessage":                      roleWrapper,
	"pinInChatMessage":                           roleUnsupported,
	"scheduledCallEditMessage":                   roleUnsupported,
	"ptvMessage":                                 roleUnsupported,
	"botInvokeMessage":                           roleWrapper,
	"callLogMesssage":                            roleUnsupported,
	"encCommentMessage":                          roleUnsupported,
	"bcallMessage":                               roleUnsupported,
	"lottieStickerMessage":                       roleWrapper,
	"eventMessage":                               roleUnsupported,
	"encEventResponseMessage":                    roleUnsupported,
	"commentMessage":                             roleUnsupported,
	"newsletterAdminInviteMessage":               roleUnsupported,
	"placeholderMessage":                         roleUnsupported,
	"albumMessage":                               roleUnsupported,
	"eventCoverImage":                            roleUnsupported,
	"stickerPackMessage":                         roleUnsupported,
	"statusMentionMessage":                       roleUnsupported,
	"pollResultSnapshotMessage":                  roleUnsupported,
	"pollCreationOptionImageMessage":             roleUnsupported,
	"associatedChildMessage":                     roleUnsupported,
	"groupStatusMentionMessage":                  roleUnsupported,
	"pollCreationMessageV4":                      roleUnsupported,
	"statusAddYours":                             roleUnsupported,
	"groupStatusMessage":                         roleUnsupported,
	"richResponseMessage":                        roleUnsupported,
	"statusNotificationMessage":                  roleUnsupported,
	"limitSharingMessage":                        roleUnsupported,
	"botTaskMessage":                             roleUnsupported,
	"questionMessage":                            roleUnsupported,
	"groupStatusMessageV2":                       roleUnsupported,
	"botForwardedMessage":                        roleWrapper,
	"statusQuestionAnswerMessage":                roleUnsupported,
	"questionReplyMessage":                       roleUnsupported,
	"questionResponseMessage":                    roleUnsupported,
	"statusQuotedMessage":                        roleUnsupported,
	"statusStickerInteractionMessage":            roleUnsupported,
	"newsletterFollowerInviteMessageV2":          roleUnsupported,
	"pollResultSnapshotMessageV3":                roleUnsupported,
	"newsletterAdminProfileMessage":              roleUnsupported,
	"spoilerMessage":                             roleWrapper,
	"conditionalRevealMessage":                   roleUnsupported,
	"pollAddOptionMessage":                       roleUnsupported,
	"eventInviteMessage":                         roleUnsupported,
	"paymentReminderMessage":                     roleUnsupported,
	"splitPaymentMessage":                        roleUnsupported,
	"newsletterAdminProfileStatusMessage":        roleUnsupported,
	"splitPaymentUpdateMessage":                  roleUnsupported,
	"musicMessage":                               roleUnsupported,
	"statusLinkPreviewMetadata":                  roleUnsupported,
	"newsletterScheduledMessage":                 roleUnsupported,
	"audioStickerMessage":                        roleWrapper,
	"instantImageMessage":                        roleUnsupported,
	"requestLocationMessage":                     roleUnsupported,
	"botGroupParticipantMessage":                 roleUnsupported,
	"requestLocationUpdateMessage":               roleUnsupported,
	"vpcRequestMessage":                          roleUnsupported,
	"instantVideoMessage":                        roleUnsupported,
	"paymentDetailsMessage":                      roleUnsupported,
}

func payloadRole(m *waE2E.Message) fieldRole {
	if !oneContent(m) {
		return roleUnclassified
	}
	var role fieldRole
	m.ProtoReflect().Range(func(f protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if messageFields[f.Name()] != roleMetadata {
			role = messageFields[f.Name()]
			return false
		}
		return true
	})
	return role
}

func holdablePayload(m *waE2E.Message) bool {
	role := payloadRole(m)
	if role == roleEncrypted {
		// Only classify known application envelopes. Decryption belongs to the SDK.
		secret := m.SecretEncryptedMessage
		if len(secret.ProtoReflect().GetUnknown()) != 0 {
			return false
		}
		switch secret.GetSecretEncType() {
		case waE2E.SecretEncryptedMessage_EVENT_EDIT, waE2E.SecretEncryptedMessage_MESSAGE_EDIT,
			waE2E.SecretEncryptedMessage_MESSAGE_SCHEDULE, waE2E.SecretEncryptedMessage_POLL_EDIT,
			waE2E.SecretEncryptedMessage_POLL_ADD_OPTION:
			return true
		}
		return false
	}
	return role == roleApplication || role == roleUnsupported
}
