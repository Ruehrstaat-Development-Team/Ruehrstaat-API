package nox

import (
	"context"
	"maps"
	"strings"

	"ruehrstaat-backend/logging"

	"github.com/google/uuid"
	noxauth "github.com/sevenitynet/octanox/auth"
	"github.com/sevenitynet/octanox/auth/totp"
)

var _ noxauth.AuditSink = Audit

type auditMapping struct {
	event   logging.SecurityEventType
	success bool
}

var auditEvents = map[string]auditMapping{
	noxauth.AuditLoginSuccess:       {logging.EventLoginSuccess, true},
	noxauth.AuditLoginFailed:        {logging.EventLoginFailed, false},
	noxauth.AuditMFASuccess:         {logging.Event2FASuccess, true},
	noxauth.AuditMFAFailed:          {logging.Event2FAFailed, false},
	noxauth.AuditRefreshReuse:       {logging.EventTokenRefreshFailed, false},
	noxauth.AuditSessionRevoked:     {logging.EventSessionRevoked, true},
	noxauth.AuditSessionsRevokedAll: {logging.EventLogoutAll, true},
	noxauth.AuditReauthSuccess:      {logging.EventReauthSuccess, true},
	noxauth.AuditDeviceApproved:     {logging.EventDeviceApproved, true},
	noxauth.AuditCredentialCloned:   {logging.EventFido2Cloned, false},
	noxauth.AuditPasswordChanged:    {logging.EventPasswordChanged, true},
	// Discord is the only social provider.
	noxauth.AuditSocialLinked:  {logging.EventDiscordLinked, true},
	totp.AuditTOTPEnrolled:     {logging.Event2FAEnabled, true},
	totp.AuditTOTPDisabled:     {logging.Event2FADisabled, true},
	totp.AuditTOTPAdminRemoved: {logging.Event2FADisabled, true},
}

// Audit writes octanox audit events to the security audit log.
func Audit(_ context.Context, event noxauth.AuditEvent) {
	mapping, ok := auditEvents[event.Type]
	if !ok {
		// Keep events of newer octanox versions instead of dropping them.
		mapping = auditMapping{logging.SecurityEventType(strings.ToUpper(event.Type)), event.Reason == ""}
	}

	details := maps.Clone(event.Meta)
	if details == nil {
		details = map[string]any{}
	}
	for key, value := range map[string]string{
		"octanox_event": event.Type,
		"method":        event.Method,
		"session_id":    event.SessionID,
		"session_type":  event.SessionType,
		"actor_id":      event.ActorSubject,
	} {
		if value != "" {
			details[key] = value
		}
	}

	var userID *uuid.UUID
	if id, err := uuid.Parse(event.Subject); err == nil {
		userID = &id
	} else if event.Subject != "" {
		details["subject"] = event.Subject
	}

	logging.LogSecurityEvent(logging.SecurityEvent{
		Timestamp:   event.Timestamp,
		EventType:   mapping.event,
		UserID:      userID,
		IPAddress:   event.IP,
		Success:     mapping.success,
		Details:     details,
		ErrorReason: event.Reason,
	})
}
