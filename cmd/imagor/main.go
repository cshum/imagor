package main

import (
	"os"
	"time"

	"github.com/getsentry/sentry-go"

	"github.com/kumparan/imagor/config"
	"github.com/kumparan/imagor/config/awsconfig"
	"github.com/kumparan/imagor/config/gcloudconfig"
	"github.com/kumparan/imagor/config/vipsconfig"
)

func main() {
	var server = config.CreateServer(
		os.Args[1:],
		vipsconfig.WithVips,
		awsconfig.WithAWS,
		gcloudconfig.WithGCloud,
	)
	if server != nil {
		server.Run()
	}
	// flush Sentry events still queued, no-op without a Sentry DSN
	sentry.Flush(2 * time.Second)
}
