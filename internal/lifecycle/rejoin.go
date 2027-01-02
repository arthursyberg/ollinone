package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/arthursyberg/OllinOne/internal/platform"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// An App reaches Caddy and the database servers on its own network, which
// the Hub joined them to. When a Release brings a newer image of one of
// them, the Core has Compose replace its container, and Compose knows only
// the platform's network: the new container is on no App's. The Hub puts
// it back, at its start and, since a Release need not replace the Hub
// itself, at every check of the Apps' health. At the same times it sees to
// the PostgreSQL servers it runs itself.

// rejoin puts Caddy and the database servers back on the network of every
// installed App that lacks them. The caller holds l.mu.
func (l *Lifecycle) rejoin(ctx context.Context) error {
	// An App whose server is down is not why others should stay off theirs.
	serversErr := l.data.EnsureServers(ctx)
	links, err := l.data.Links(ctx)
	if err != nil {
		return errors.Join(serversErr, err)
	}
	networks, err := l.docker.appNetworks(ctx)
	if err != nil {
		return errors.Join(serversErr, err)
	}
	// The networks Caddy and each database server belong on, with the App
	// each network is of.
	caddy := map[string]string{}
	databases := map[provisioner.ServerLink]map[string]string{}
	for appID, netName := range networks {
		caddy[netName] = appID
		for _, link := range links[appID] {
			if databases[link] == nil {
				databases[link] = map[string]string{}
			}
			databases[link][netName] = appID
		}
	}
	errs := []error{serversErr, l.rejoinService(ctx, "caddy", l.caddyAliases(), caddy)}
	for link, on := range databases {
		errs = append(errs, l.rejoinService(ctx, link.Service, []string{link.Alias}, on))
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

// leaveServers takes the database servers the Hub runs itself that are not
// in servers off the App's network, as after a restore moved its database.
func (e *engine) leaveServers(ctx context.Context, appID string, servers []provisioner.ServerLink) error {
	netName, err := e.appNetwork(ctx, appID)
	if err != nil {
		return err
	}
	res, err := e.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: make(client.Filters).
		Add("label", platform.LabelInstance+"="+e.instance).
		Add("label", platform.LabelService).
		Add("network", netName)})
	if err != nil {
		return fmt.Errorf("lifecycle: docker: %w", err)
	}
	var errs []error
	for _, c := range res.Items {
		service := c.Labels[platform.LabelService]
		if _, app := c.Labels[platform.LabelApp]; app ||
			slices.ContainsFunc(servers, func(s provisioner.ServerLink) bool { return s.Service == service }) {
			continue
		}
		if _, err := e.cli.NetworkDisconnect(ctx, netName, client.NetworkDisconnectOptions{Container: c.ID, Force: true}); err != nil {
			errs = append(errs, fmt.Errorf("lifecycle: taking %s off the App's network: %w", service, err))
		}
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
