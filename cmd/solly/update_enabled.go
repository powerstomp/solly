//go:build !nopackageupdate

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/powerstomp/solly/internal/selfupdate"
)

func runUpdate(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("solly update", flag.ContinueOnError)
	fs.SetOutput(out)
	channelStr := fs.String("channel", string(selfupdate.ChannelStable), "release channel (stable or unstable)")
	targetVer := fs.String("version", "", "install a specific release tag (e.g. v0.3.2 or v0.4.0-rc.1)")
	checkOnly := fs.Bool("check", false, "check for updates without downloading or installing")
	force := fs.Bool("force", false, "override same-version, downgrade, snapshot, and 0.x compat guards")
	if err := fs.Parse(args); err != nil {
		return err
	}

	channel, err := selfupdate.ParseChannel(*channelStr)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	res, err := selfupdate.Run(ctx, selfupdate.Options{
		Channel:       channel,
		TargetVersion: *targetVer,
		CheckOnly:     *checkOnly,
		Force:         *force,
	})
	if err != nil {
		return err
	}

	switch res.Status {
	case selfupdate.StatusUpToDate:
		_, _ = fmt.Fprintf(out, "solly is up to date (%s).\n", res.CurrentVersion)
	case selfupdate.StatusUpdateAvailable:
		kind := "release"
		if res.Prerelease {
			kind = "prerelease"
		}
		_, _ = fmt.Fprintf(out, "Update available (%s): %s -> %s (%s)\n", kind, res.CurrentVersion, res.TargetTag, res.ReleaseURL)
		if res.CompatBoundaryCross {
			_, _ = fmt.Fprintln(out, "Note: this crosses a 0.x compatibility boundary; pass --force to install.")
		}
	case selfupdate.StatusUpdated:
		_, _ = fmt.Fprintf(out, "Updated solly %s -> %s.\n", res.CurrentVersion, res.TargetTag)
		if res.NeedsRestartCleanup {
			_, _ = fmt.Fprintln(out, "Note: previous binary was renamed to .old and will be removed on next startup.")
		}
		_, _ = fmt.Fprintln(out, "Restart solly serve (e.g. systemctl restart solly) to run the new version.")
	}
	return nil
}
