package internal

import "github.com/layervai/qurl-integrations/apps/slack/internal/slacklog"

func sanitizeLogValue(value string) string {
	return slacklog.Value(value)
}
