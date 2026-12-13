// Command genduty watches GenLayer validators and alerts on Telegram, Discord, PagerDuty or Gotify.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kynraze/genduty/internal/alert"
	"github.com/kynraze/genduty/internal/config"
	"github.com/kynraze/genduty/internal/monitor"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	path := flag.String("config", "config.yml", "path to the config file")
	once := flag.Bool("once", false, "run every check once, print a report and exit (no alerts sent)")
	test := flag.Bool("test-alert", false, "send one test message to every configured channel and exit")
	debug := flag.Bool("debug", false, "verbose logging")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("genduty", version)
		return
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	if err := run(*path, *once, *test, log); err != nil {
		log.Error("genduty stopped", "err", err)
		os.Exit(1)
	}
}

// senders returns every enabled channel, each with its severity floor.
func senders(cfg *config.Config) []alert.Sender {
	var out []alert.Sender
	add := func(on bool, min alert.Severity, s alert.Sender) {
		if on {
			out = append(out, alert.AtLeast{Sender: s, Min: min})
		}
	}
	a := cfg.Alerts
	if t := a.Telegram; t != nil {
		add(t.On(), t.Min(), alert.Telegram{Token: t.Token, ChatID: t.ChatID, ThreadID: t.ThreadID})
	}
	if d := a.Discord; d != nil {
		add(d.On(), d.Min(), alert.Discord{Webhook: d.Webhook})
	}
	if p := a.PagerDuty; p != nil {
		add(p.On(), p.Min(), alert.PagerDuty{RoutingKey: p.RoutingKey})
	}
	if g := a.Gotify; g != nil {
		add(g.On(), g.Min(), alert.Gotify{URL: g.URL, Token: g.Token})
	}
	return out
}

func run(path string, once, test bool, log *slog.Logger) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	out := senders(cfg)
	if test {
		if len(out) == 0 {
			return fmt.Errorf("no alert channel configured")
		}
		// Critical and keyed, so it passes every severity floor and PagerDuty takes it;
		// the resolution that follows closes the test incident.
		msg := alert.Message{Key: "test", Severity: alert.Critical, Title: "genduty test message",
			Body: fmt.Sprintf("genduty %s can reach this channel. A resolved message follows.", version)}
		done := msg
		done.Resolved = true
		for _, s := range out {
			for _, m := range []alert.Message{msg, done} {
				tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				err := s.Send(tctx, m)
				cancel()
				if err != nil {
					return fmt.Errorf("%s: %w", s.Name(), err)
				}
			}
			fmt.Println(s.Name() + ": sent")
		}
		return nil
	}

	m, err := monitor.New(cfg, out, log)
	if err != nil {
		return err
	}
	vctx, cancel := context.WithTimeout(ctx, time.Minute)
	err = m.Validate(vctx)
	cancel()
	if err != nil {
		return err
	}
	if once {
		rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		return m.Report(rctx, os.Stdout, "")
	}
	if len(out) == 0 {
		log.Warn("no alert channel configured: alerts only go to this log")
	}
	log.Info("genduty started", "version", version, "network", cfg.Contracts.Name, "validators", len(cfg.Validators))
	if t := cfg.Alerts.Telegram; t != nil && t.On() && t.CommandsOn() {
		bot := alert.Telegram{Token: t.Token, ChatID: t.ChatID, ThreadID: t.ThreadID}
		go bot.Listen(ctx, m.Command, log)
		log.Info("telegram commands on", "chat", t.ChatID)
	}
	m.Run(ctx)
	return nil
}
