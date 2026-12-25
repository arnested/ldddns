package main

import (
	"context"
	"fmt"
	"strconv"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/holoplot/go-avahi"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
	internalContainer "ldddns.arnested.dk/internal/container"
	"ldddns.arnested.dk/internal/hostname"
	"ldddns.arnested.dk/internal/log"
)

//nolint:cyclop
func handleContainer(
	ctx context.Context,
	docker *client.Client,
	containerID string,
	egs *entryGroups,
	status events.Action,
	config Config,
) error {
	if status == "destroy" {
		egs.free(containerID)

		return nil
	}

	if status == "die" || status == "pause" {
		return resetContainer(egs, containerID)
	}

	result, err := docker.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		// Docker can remove a container before ldddns handles its disconnect.
		if status == "disconnect" && cerrdefs.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("inspecting container: %w", err)
	}

	containerInfo := internalContainer.Container{InspectResponse: result.Container}

	if ignoreOneoff(containerInfo, config) || containerInfo.Ignored() {
		return nil
	}

	var ipNumbers []string

	// Rename and network events also come from containers that do not run.
	if containerInfo.Running() {
		ipNumbers = containerInfo.IPAddresses()
	}

	entryGroup, commit, err := egs.get(containerID, len(ipNumbers) > 0)
	defer commit()

	if err != nil {
		return fmt.Errorf("cannot get entry group for container: %w", err)
	}

	err = resetEntryGroup(entryGroup)
	if err != nil {
		return err
	}

	if len(ipNumbers) == 0 {
		return nil
	}

	return addEntries(entryGroup, containerInfo, ipNumbers, config)
}

// addEntries adds the hostnames and services of a container to an entry group.
func addEntries(
	entryGroup *avahi.EntryGroup,
	containerInfo internalContainer.Container,
	ipNumbers []string,
	config Config,
) error {
	hostnames, err := hostname.Hostnames(containerInfo, config.HostnameLookup)
	if err != nil {
		return fmt.Errorf("getting hostnames: %w", err)
	}

	// The services use the first hostname that Avahi accepts.
	serviceHostname := ""

	for _, hostname := range hostnames {
		if addAddress(entryGroup, hostname, ipNumbers) && serviceHostname == "" {
			serviceHostname = hostname
		}
	}

	if serviceHostname != "" {
		addServices(entryGroup, serviceHostname, ipNumbers, containerInfo.Services(), containerInfo.Name())
	}

	return nil
}

// resetContainer removes the entries of a container without creating an
// entry group for it.
func resetContainer(egs *entryGroups, containerID string) error {
	entryGroup, commit, err := egs.get(containerID, false)
	defer commit()

	if err != nil {
		return fmt.Errorf("cannot get entry group for container: %w", err)
	}

	return resetEntryGroup(entryGroup)
}

// resetEntryGroup removes all entries from an entry group. A nil group is
// a container without a group, so there is nothing to reset.
func resetEntryGroup(entryGroup *avahi.EntryGroup) error {
	if entryGroup == nil {
		return nil
	}

	empty, err := entryGroup.IsEmpty()
	if err != nil {
		return fmt.Errorf("checking whether Avahi entry group is empty: %w", err)
	}

	if !empty {
		err := entryGroup.Reset()
		if err != nil {
			return fmt.Errorf("resetting Avahi entry group: %w", err)
		}
	}

	return nil
}

func ignoreOneoff(containerInfo internalContainer.Container, config Config) bool {
	if !config.IgnoreDockerComposeOneoff {
		return false
	}

	oneoff, ok := containerInfo.Config.Labels["com.docker.compose.oneoff"]
	if !ok {
		return false
	}

	if oneoff != "True" {
		return false
	}

	log.Logf(log.PriNotice, "Ignoring oneoff container: %s", containerInfo.ID)

	return true
}

// handleExistingContainers adds the containers that already run. It returns an
// error if it cannot list them, because no later event makes up for that.
func handleExistingContainers(ctx context.Context, config Config, docker *client.Client, egs *entryGroups) error {
	result, err := docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return fmt.Errorf("getting container list: %w", err)
	}

	handleContainers(ctx, config, docker, egs, result.Items)

	return nil
}

// handleContainers adds each container in a list. It only logs errors, so that
// one bad container does not stop ldddns from handling the next one.
func handleContainers(
	ctx context.Context,
	config Config,
	docker *client.Client,
	egs *entryGroups,
	containers []container.Summary,
) {
	for _, summary := range containers {
		if ctx.Err() != nil {
			return
		}

		err := handleContainer(ctx, docker, summary.ID, egs, "start", config)
		if err != nil {
			log.Logf(log.PriErr, "handling container: %v", err)
		}
	}
}

// eventContainerID returns the ID of the container that an event is about. It
// returns an empty string for an event that is not about a container.
func eventContainerID(msg events.Message) string {
	if msg.Type == events.NetworkEventType {
		return msg.Actor.Attributes["container"]
	}

	return msg.Actor.ID
}

func listen(ctx context.Context, config Config, docker *client.Client, egs *entryGroups, started time.Time) {
	filter := make(client.Filters)
	filter.Add("type", "container")
	filter.Add("type", "network")
	filter.Add("event", "connect")
	filter.Add("event", "destroy")
	filter.Add("event", "die")
	filter.Add("event", "disconnect")
	filter.Add("event", "pause")
	filter.Add("event", "rename")
	filter.Add("event", "start")
	filter.Add("event", "unpause")

	result := docker.Events(ctx, client.EventsListOptions{
		Filters: filter,
		Since:   strconv.FormatInt(started.Unix(), 10),
		Until:   "",
	})

	for {
		select {
		case err := <-result.Err:
			// A cancelled context always ends the event stream with an
			// error, so there is no separate case for ctx.Done().
			if ctx.Err() != nil {
				return
			}

			panic(fmt.Errorf("go error reading docker events: %w", err))
		case msg := <-result.Messages:
			containerID := eventContainerID(msg)
			if containerID == "" {
				continue
			}

			err := handleContainer(ctx, docker, containerID, egs, msg.Action, config)
			if err != nil {
				log.Logf(log.PriErr, "handling container: %v", err)
			}
		}
	}
}
