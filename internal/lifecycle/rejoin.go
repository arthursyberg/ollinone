package lifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/arthursyberg/OllinOne/internal/platform"
)

// An App reaches Caddy and the database servers on its own network, which
// the Hub joined them to. When a Release brings a newer image of one of
// them, the Core has Compose replace its container, and Compose knows only
// the platform's network: the new container is on no App's. The Hub puts
// it back, at its start and, since a Release need not replace the Hub
// itself, at every check of the Apps' health.

// rejoin puts Caddy and the database servers back on the network of every
// installed App that lacks them. The caller holds l.mu.
func (l *Lifecycle) rejoin(ctx context.Context) error {
	engines, err := l.data.Engines(ctx)
	if err != nil {
		return err
	}
	networks, err := l.docker.appNetworks(ctx)
	if err != nil {
		return err
	}
	// The networks Caddy and each engine's server belong on, with the App
	// each network is of.
	caddy := map[string]string{}
	databases := map[string]map[string]string{}
	for appID, netName := range networks {
		caddy[netName] = appID
		for _, engine := range engines[appID] {
			if databases[engine] == nil {
				databases[engine] = map[string]string{}
			}
			databases[engine][netName] = appID
		}
	}
	errs := []error{l.rejoinService(ctx, "caddy", l.caddyAliases(), caddy)}
	for engine, on := range databases {
		if s, ok := databaseServers[engine]; ok {
			errs = append(errs, l.rejoinService(ctx, s.service, []string{s.alias}, on))
		}
	}
	return errors.Join(errs...)
}

// rejoinService joins the service's container to each of the networks, a
// map to the App each is of, that it is not on.
func (l *Lifecycle) rejoinService(ctx context.Context, service string, aliases []string, networks map[string]string) error {
	if len(networks) == 0 {
		return nil
	}
	c, err := platform.Container(ctx, l.docker.cli, l.docker.instance, service)
	if err != nil {
		return fmt.Errorf("lifecycle: %w", err)
	}
	var errs []error
	for netName, appID := range networks {
		if c.NetworkSettings != nil && c.NetworkSettings.Networks[netName] != nil {
			continue
		}
		if err := l.docker.join(ctx, netName, service, c.ID, aliases); err != nil {
			errs = append(errs, err)
			continue
		}
		l.log.Info("put a replaced container back on an App's network", "service", service, "app", appID)
	}
	return errors.Join(errs...)
}

// join puts a platform service's container on an App's network, where it
// answers to aliases. A negative gateway priority keeps its default route
// on the platform network: were the App's network to take it over,
// connections through Caddy's published ports would break.
func (e *engine) join(ctx context.Context, netName, service, containerID string, aliases []string) error {
	if _, err := e.cli.NetworkConnect(ctx, netName, client.NetworkConnectOptions{
		Container:      containerID,
		EndpointConfig: &network.EndpointSettings{Aliases: aliases, GwPriority: -1},
	}); err != nil {
		return fmt.Errorf("lifecycle: joining %s to the App's network: %w", service, err)
	}
	return nil
}
