// Command hub runs the OllinOne Hub: the web app a Core serves.
//
// It is configured through environment variables (see config.go) and is
// normally started by deploy/compose.yaml together with its PostgreSQL,
// Valkey and Caddy.
package main

import (
	_ "time/tzdata" // the nightly backup runs at a local time

	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/api"
	"github.com/arthursyberg/OllinOne/internal/appupdates"
	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/internal/homenet"
	"github.com/arthursyberg/OllinOne/internal/identity"
	"github.com/arthursyberg/OllinOne/internal/internet"
	"github.com/arthursyberg/OllinOne/internal/lifecycle"
	"github.com/arthursyberg/OllinOne/internal/notices"
	"github.com/arthursyberg/OllinOne/internal/oidcprovider"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
	"github.com/arthursyberg/OllinOne/internal/push"
	"github.com/arthursyberg/OllinOne/internal/restrictions"
	"github.com/arthursyberg/OllinOne/internal/router"
	"github.com/arthursyberg/OllinOne/internal/secrets"
	"github.com/arthursyberg/OllinOne/internal/sources"
	"github.com/arthursyberg/OllinOne/internal/sqlitecopy"
	"github.com/arthursyberg/OllinOne/internal/sshkey"
	"github.com/arthursyberg/OllinOne/internal/store"
	"github.com/arthursyberg/OllinOne/internal/tunnel"
	"github.com/arthursyberg/OllinOne/internal/updates"
	"github.com/arthursyberg/OllinOne/web"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "sqlite" {
		// The Hub runs its own image with this, next to an App's storage.
		os.Exit(sqlitecopy.Main(os.Args[2:], os.Stdout, os.Stderr))
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("hub stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	online := internet.New(cfg.InternetAddresses)
	backupCfg := backup.Config{
		Internet:      online,
		Instance:      cfg.Instance,
		KeyFile:       cfg.BackupKeyFile,
		HubSecretsDir: filepath.Dir(cfg.SecretsKeyFile),
		StagingDir:    cfg.BackupStagingDir,
		At:            cfg.BackupAt,
		MaxAge:        cfg.BackupMaxAge,
		TestEvery:     cfg.BackupTestEvery,
		HostFolders:   cfg.BackupHostFolders,
		UpdateReserve: cfg.UpdateReserve,
	}
	// A whole-Hub restore first-run setup started puts the Hub's state
	// back now, before anything reads it; its Apps come back below.
	restoring, err := backup.ResumeHubRestore(ctx, backupCfg, cfg.DatabaseURL, log)
	if err != nil {
		return err
	}

	db, err := store.Open(ctx, cfg.DatabaseURL, 60*time.Second)
	if err != nil {
		return err
	}
	defer db.Close()

	home, err := homenet.Parse(cfg.HomeNetworks)
	if err != nil {
		return err
	}
	var tun *tunnel.Service
	rt := router.New(router.Config{
		Routes:        func(ctx context.Context) (string, string, bool, error) { return tun.Routes(ctx) },
		LocalListener: "caddy:443",
		LocalHost:     cfg.HubName,
		LocalAccess:   func(ctx context.Context) (bool, error) { return tun.LocalAccess(ctx) },
		CaddyAdmin:    cfg.CaddyAdmin,
		HoldsDir:      cfg.AppHoldsDir,
		HubHosts:      cfg.HubHosts,
		HomeRanges:    home.Ranges(),
		HubUpstream:   cfg.HubUpstream,
	})
	var srcs []sources.Source
	if cfg.OfficialSource != "" {
		srcs = append(srcs, sources.Source{Name: sources.Official, URL: cfg.OfficialSource, Key: cfg.OfficialKey})
	}
	if cfg.CommunitySource != "" {
		srcs = append(srcs, sources.Source{Name: sources.Community, URL: cfg.CommunitySource, Key: cfg.CommunityKey})
	}
	shop := sources.New(srcs, cfg.SourcesCache, log)
	shop.PauseOffline(online.Online)
	problems := alerts.New(db)
	shop.CommunityReachable = func(ctx context.Context, reachable bool) {
		var err error
		if reachable {
			err = problems.Clear(ctx, alerts.SourceUnreachable, string(sources.Community))
		} else {
			err = problems.Raise(ctx, alerts.SourceUnreachable, string(sources.Community), "The Community Source is unreachable. The Hub will try again.")
		}
		if err != nil {
			log.Warn("recording Community Source availability", "err", err)
		}
	}
	if cfg.CommunitySource == "" {
		shop.CommunityReachable(ctx, true)
	}

	box, err := secrets.LoadOrCreateKey(cfg.SecretsKeyFile)
	if err != nil {
		return err
	}
	sec := secrets.NewStore(db, box)
	pages := push.New(push.Config{DB: db, Secrets: sec, Home: home, Log: log,
		Online: func() bool { return online.Online(ctx) }})
	volumes, err := provisioner.NewDockerVolumes(cfg.Instance)
	if err != nil {
		return err
	}
	defer volumes.Close()
	hubRole := db.Config().ConnConfig
	servers, err := provisioner.NewDockerServers(provisioner.ServersConfig{
		Instance: cfg.Instance, Network: cfg.PlatformNetwork, SocketDir: hubRole.Host,
		User: hubRole.User, Password: hubRole.Password, Log: log,
		Images: cfg.PostgresImages, IsolatedImages: cfg.IsolatedPostgresImages,
	})
	if err != nil {
		return err
	}
	defer servers.Close()
	dataCfg := provisioner.Config{
		Postgres: db, PostgresHost: "postgres", PostgresPort: 5432,
		RedisHost: "redis", RedisPort: 6379,
		Volumes: volumes,
		Servers: servers,
		Secrets: sec,
	}
	if cfg.ValkeySocket != "" {
		valkey, err := connectValkey(ctx, cfg.ValkeySocket, cfg.ValkeyPasswordFile, 60*time.Second)
		if err != nil {
			return err
		}
		defer valkey.Close()
		dataCfg.Valkey = valkey
	}

	// The Tunnel tells the Hub's issuer and every App its domain when
	// first-run setup sets it or an Admin changes it; both are made below,
	// with the domain saved.
	var (
		oidc *oidcprovider.Provider
		apps *lifecycle.Lifecycle
	)
	users := identity.New(db)
	connector, err := tunnel.NewDockerConnector(cfg.Instance, cfg.CloudflaredImage, cfg.PlatformNetwork)
	if err != nil {
		return err
	}
	defer connector.Close()
	tun = tunnel.New(tunnel.Config{
		DB: db, Box: box, Connector: connector, CheckTimeout: cfg.TunnelCheckTimeout,
		SetupTokenLifetime: cfg.SetupTokenLifetime, RepairAfter: cfg.TunnelRepairAfter, Internet: online, Log: log,
		Trial: func(ctx context.Context, domain string) error {
			if domain == "" {
				return rt.SetTrialHub(ctx, "")
			}
			return rt.SetTrialHub(ctx, tunnel.HubHost(domain))
		},
		ServeLocal: rt.Reload,
		Apply: func(ctx context.Context, domain string) error {
			if err := oidc.SetHubURL(hubURL(cfg.HubName, domain)); err != nil {
				return err
			}
			return apps.SetTunnelDomain(ctx, domain)
		},
		EndSessions: func(ctx context.Context, tx pgx.Tx) error {
			return errors.Join(users.EndAllSessions(ctx, tx), oidc.RevokeAll(ctx, tx))
		},
	})
	// A restored Hub keeps the backup's saved Ingress unless the Admin
	// explicitly asked to replace it with this Core's access settings.
	if restoring != nil {
		if replace, ok := restoring.ReplaceIngress(); ok {
			if err := tun.Adopt(ctx, replace); err != nil {
				return err
			}
		}
		if err := pages.ForgetBrowsers(ctx); err != nil {
			return err
		}
	}
	domain, err := tun.Domain(ctx)
	if err != nil {
		return err
	}

	restricted := restrictions.New(db)
	oidc, err = oidcprovider.New(ctx, db, users, restricted, hubURL(cfg.HubName, domain), router.InternalURL(cfg.HubName), log)
	if err != nil {
		return err
	}

	data := provisioner.New(dataCfg)
	if err := data.LearnDeclared(ctx); err != nil {
		log.Error("reading what Apps say of their App Data", "err", err)
	}
	var backups *backup.Backup
	notify, err := notices.New(ctx, notices.Config{
		SyncDeletionLog: func(ctx context.Context) error { return backups.SyncDeletionLog(ctx) },
		CaddyInternal:   cfg.CaddyInternal,
		RetryMin:        cfg.NoticeRetryMin,
		RetryMax:        time.Hour,
	}, db, log)
	if err != nil {
		return err
	}
	apps, err = lifecycle.New(lifecycle.Config{
		Instance:      cfg.Instance,
		AppDomain:     cfg.AppDomain,
		CaddyInternal: cfg.CaddyInternal,
		StartTimeout:  cfg.AppStartTimeout,
		HubName:       cfg.HubName,
		TunnelDomain:  domain,
		Notices:       notify,
		RestoreKept: func(ctx context.Context, backupID, appID string, through backup.RestoreFunc) error {
			return backups.RestoreThrough(ctx, backupID, appID, through)
		},
	}, db, shop, data, sec, rt, oidc, log)
	if err != nil {
		return err
	}
	defer apps.Close()

	backups, err = backup.New(backupCfg, db, data, sec, dataCfg.Valkey, apps, problems, log)
	if err != nil {
		return err
	}
	defer backups.Close()
	if err := backups.StopLeftovers(ctx); err != nil {
		// Docker trouble must not keep the Hub itself from starting.
		log.Error("stopping backups and restores the Hub left running when it stopped", "err", err)
	}
	if err := backups.SyncDeletionLog(ctx); err != nil {
		return err
	}
	appUpdates := appupdates.New(db, shop, apps, backups, data, problems, log)
	var caddyConfigured atomic.Bool
	// restart ends the Hub so Docker starts it again: a whole-Hub restore
	// runs as the Hub starts.
	restart := make(chan struct{})
	var restartOnce sync.Once
	// In Scoped Host Mode SSH belongs to the machine's own administrator.
	var repairKey *sshkey.Store
	if !cfg.ScopedHost {
		repairKey = sshkey.NewStore(cfg.SSHKeyFile, db, cfg.SSHSetupWindow)
	}
	updateStatus := updates.Reader{Path: cfg.UpdateStatusFile}
	handler := api.New(api.Deps{
		Web:                 web.Dist(),
		LocalURL:            hubURL(cfg.HubName, ""),
		AppDomain:           cfg.AppDomain,
		RootCertificate:     rt.RootCertificate,
		Identity:            users,
		OIDC:                oidc,
		Restrictions:        restricted,
		Shop:                shop,
		Lifecycle:           apps,
		Notices:             notify,
		Alerts:              problems,
		Push:                pages,
		Backup:              backups,
		AppUpdates:          appUpdates,
		Home:                home,
		Proxies:             homenet.ResolvingProxies(cfg.TrustedProxies, time.Minute),
		CoreManagesDisk:     cfg.CoreManagesDisk,
		DiskRecoveryKeyFile: cfg.DiskRecoveryKeyFile,
		SSHKey:              repairKey,
		Updates:             updateStatus,
		UpdateRequests:      updates.NewRequester(cfg.UpdateRequestDir, updateStatus),
		Tunnel:              tun,
		Internet:            online,
		Restart:             func() { restartOnce.Do(func() { close(restart) }) },
		Ready: func(ctx context.Context) error {
			if !caddyConfigured.Load() {
				return errors.New("caddy is not configured yet")
			}
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			return db.Ping(ctx)
		},
		Log: log,
	})
	srv := &http.Server{Addr: cfg.Listen, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("hub listening", "addr", cfg.Listen, "hosts", cfg.HubHosts)

	// Apps of a restored Hub come back before anything else touches them.
	if restoring != nil {
		backups.FinishHubRestore(ctx, restoring, apps)
		if err := appUpdates.WaitForNextNight(ctx); err != nil {
			return err
		}
	}

	// Recover rolls back installs a stopped Hub left unfinished and pushes
	// every installed App's route to Caddy with the Hub's own.
	syncCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	err = apps.Recover(syncCtx)
	cancel()
	if err != nil {
		return err
	}
	caddyConfigured.Store(true)
	log.Info("caddy configured")
	// Docker keeps cloudflared running across restarts; this only starts
	// it again if it went missing.
	if err := tun.Resume(ctx); err != nil {
		log.Error("resuming the Tunnel", "err", err)
	}
	// Bring back the Apps whose update the Hub stopped during. They stay
	// shut until then, and nothing else waits for them.
	go appUpdates.Recover(ctx)
	// Watch the internet connection: what needs it pauses while it is gone.
	go online.Run(ctx, cfg.CheckInterval, func(st internet.State) {
		if st.Online {
			log.Info("the internet is back")
			shop.Resume()
			pages.Resume(ctx)
		} else {
			log.Warn("no internet connection: remote backups and the Shop are paused")
		}
	})
	// Push Critical Alerts to the Admin's browsers.
	go pages.Run(ctx, cfg.CheckInterval, problems.Raised())
	// Watch Apps' health and the data disk's free space, raising Alerts.
	go apps.Watch(ctx, cfg.CheckInterval, problems)
	// Watch the Tunnel: an Alert, and Tunnel Repair, once it stays down.
	go tun.Renew(ctx)
	go tun.Watch(ctx, cfg.CheckInterval, problems)
	dataDisk := &alerts.DiskWatcher{Path: cfg.DataDiskPath, AlertPercent: cfg.DiskAlertPercent, Alerts: problems, Log: log}
	go dataDisk.Run(ctx, cfg.CheckInterval)
	coreUpdates := &updates.Watcher{Status: updateStatus, Alerts: problems, Log: log}
	go coreUpdates.Run(ctx, cfg.CheckInterval)
	go backups.Run(ctx, cfg.CheckInterval)
	go notify.Run(ctx, cfg.CheckInterval, func(ctx context.Context) error {
		_, err := users.EraseDue(ctx, notices.QueueDeletion)
		return err
	})
	go shop.Run(ctx, cfg.SourcesRefreshInterval, nil)
	go appUpdates.Run(ctx, cfg.CheckInterval, appupdates.Nightly{
		Hour: cfg.AppUpdatesAt.Hour(), Minute: cfg.AppUpdatesAt.Minute(),
		Refresh: shop.Refresh, Online: online.Online,
		Busy: func() bool {
			st, err := updateStatus.Status()
			return err == nil && st.UnderWay(time.Now()) != nil
		},
	})

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-restart:
		log.Info("restarting to restore the Hub from its backup")
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

// hubURL is the Hub's address: https://hub.<domain> once first-run setup
// has the Tunnel's domain, its own name only before.
func hubURL(hubName, domain string) string {
	if domain != "" {
		return tunnel.HubURL(domain)
	}
	return "https://" + hubName
}

// connectValkey signs in to Valkey as its hub user over its Unix socket,
// waiting up to wait for it to answer.
func connectValkey(ctx context.Context, socket, passwordFile string, wait time.Duration) (*redis.Client, error) {
	deadline := time.Now().Add(wait)
	for {
		pw, err := os.ReadFile(passwordFile)
		if err == nil {
			rdb := redis.NewClient(&redis.Options{
				Network:  "unix",
				Addr:     socket,
				Username: "hub",
				Password: strings.TrimSpace(string(pw)),
			})
			if err = rdb.Ping(ctx).Err(); err == nil {
				return rdb, nil
			}
			rdb.Close()
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("valkey not reachable at %s: %w", socket, err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
