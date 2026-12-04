package apimap

import (
	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/settings"
)

// TeamsWebhookURL is the shared Teams webhook redactor.
func TeamsWebhookURL(raw string) string {
	return config.RedactWebhookURL(raw)
}

// SystemSettings projects public settings, redacting catalog URL credentials.
func SystemSettings(v settings.PublicValues) apidto.SystemSettings {
	return apidto.SystemSettings{
		CatalogURL:      RedactURLCredentials(v.CatalogURL),
		TeamsWebhookURL: v.TeamsWebhookURL,
		TeamsConfigured: v.TeamsConfigured,
	}
}

// SystemConfig projects the redacted allow-list, live counts and backend verdicts.
func SystemConfig(c config.RedactedConfig) apidto.SystemConfig {
	out := apidto.SystemConfig{
		Server:    apidto.SystemServer{Host: c.Server.Host, Port: c.Server.Port, PublicBaseURL: c.Server.PublicBaseURL},
		Database:  apidto.SystemDatabase{Configured: c.Database.Configured},
		Workspace: apidto.SystemWorkspace{Path: c.Workspace.Path},
		LLM:       apidto.SystemLLM{Provider: c.LLM.Provider, APIKey: c.LLM.APIKey},
		Logging:   apidto.SystemLogging{Level: c.Logging.Level, File: c.Logging.File},
		Tracing:   apidto.SystemTracing{Enabled: c.Tracing.Enabled, ExportDir: c.Tracing.ExportDir},
		Queue: apidto.SystemQueue{
			GlobalCap:    c.Queue.GlobalCap,
			PerUserCap:   c.Queue.PerUserCap,
			RunningCount: c.Queue.RunningCount,
			QueuedCount:  c.Queue.QueuedCount,
			WaitingCount: c.Queue.WaitingCount,
		},
		Teams: apidto.SystemTeams{Enabled: c.Teams.Enabled, WebhookURL: c.Teams.WebhookURL},
		Auth:  apidto.SystemAuth{Mode: c.Auth.Mode, OIDCConfigured: c.Auth.OIDCConfigured},
	}
	if c.Backends != nil {
		out.Backends = make([]apidto.SystemBackend, 0, len(c.Backends))
		for _, b := range c.Backends {
			out.Backends = append(out.Backends, apidto.SystemBackend{Name: b.Name, State: b.State})
		}
	}
	return out
}

// TeamsConfig projects the shared settings, always redacting the webhook URL.
func TeamsConfig(t config.TeamsSettings) apidto.TeamsConfig {
	return apidto.TeamsConfig{Enabled: t.Enabled, WebhookURL: TeamsWebhookURL(t.WebhookURL)}
}

// QueueConfig builds the queue cap update response.
func QueueConfig(r settings.QueueConfigResult) apidto.QueueConfig {
	return apidto.QueueConfig{GlobalCap: r.GlobalCap, PerUserCap: r.PerUserCap}
}
