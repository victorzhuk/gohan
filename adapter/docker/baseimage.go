package docker

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// LabelBaseImage marks the locally provisioned trusted base image.
const LabelBaseImage = "gohan.sandbox.base"

// provisionTimeout bounds one provisioning run: the install is local
// unpacking from a host cache, never a download.
const provisionTimeout = 120 * time.Second

// ensureBaseImage makes the client's base image carry iptables,
// ip6tables and capsh so policy setup never installs packages at run
// time. It is idempotent: a labelled base image whose probe confirms
// the three binaries is left untouched. The install runs in a
// network-less container from a host APK cache bind-mounted read-only,
// so provisioning needs no container internet.
func (c *Client) ensureBaseImage(ctx context.Context, apkCacheDir string) error {
	insp, err := c.api.ImageInspect(ctx, c.baseImage)
	switch {
	case isNotFound(err):
		if err := c.pullBaseImage(ctx); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("docker: inspect base image %s: %w", c.baseImage, err)
	case insp.Config != nil && insp.Config.Labels[LabelBaseImage] == "true":
		if code, err := c.probeBaseImage(ctx); err == nil && code == 0 {
			return nil
		}
	}
	return c.rebuildBaseImage(ctx, apkCacheDir)
}

// pullBaseImage restores the base image tag after a local removal; the
// daemon fetches over the host network, containers never do.
func (c *Client) pullBaseImage(ctx context.Context) error {
	res, err := c.api.ImagePull(ctx, c.baseImage, client.ImagePullOptions{})
	if err != nil {
		return fmt.Errorf("docker: pull base image %s: %w", c.baseImage, err)
	}
	defer func() { _ = res.Close() }()
	if err := res.Wait(ctx); err != nil {
		return fmt.Errorf("docker: pull base image %s: %w", c.baseImage, err)
	}
	return nil
}

// probeBaseImage asserts the three binaries in a one-shot network-less
// container and returns its exit code.
func (c *Client) probeBaseImage(ctx context.Context) (int64, error) {
	created, err := c.api.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:       c.baseImage,
			Cmd:         []string{"sh", "-c", "command -v iptables && command -v ip6tables && command -v capsh"},
			StopTimeout: &immediateStop,
		},
		HostConfig: &container.HostConfig{NetworkMode: container.NetworkMode("none")},
	})
	if err != nil {
		return -1, fmt.Errorf("docker: create base image probe: %w", err)
	}
	defer func() { _ = removeContainer(ctx, c.api, created.ID, true) }()
	return awaitContainer(ctx, c.api, created.ID)
}

// rebuildBaseImage installs iptables and libcap from the host APK cache
// in a network-less container and commits the result onto the base
// image tag. NetworkMode none is deliberate: provisioning must succeed
// with no container network at all.
func (c *Client) rebuildBaseImage(ctx context.Context, apkCacheDir string) error {
	pctx, cancel := context.WithTimeout(ctx, provisionTimeout)
	defer cancel()
	created, err := c.api.ContainerCreate(pctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:       c.baseImage,
			Cmd:         []string{"sh", "-c", "apk add --no-cache --allow-untrusted /pkgs/*.apk"},
			StopTimeout: &immediateStop,
			Labels:      map[string]string{LabelBaseImage: "true"},
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode("none"),
			Binds:       []string{apkCacheDir + ":/pkgs:ro"},
		},
	})
	if err != nil {
		return fmt.Errorf("docker: create provision container: %w", err)
	}
	// The log tail is read through the same bounded context before the
	// deferred removal runs, so a failed install names its cause.
	defer func() { _ = removeContainer(pctx, c.api, created.ID, true) }()
	code, err := awaitContainer(pctx, c.api, created.ID)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("docker: provision base image %s: apk exit %d: %s",
			c.baseImage, code, c.apkLogTail(pctx, created.ID))
	}
	if _, err := c.api.ContainerCommit(pctx, created.ID, client.ContainerCommitOptions{
		Reference: c.baseImage,
		NoPause:   true,
		Config:    &container.Config{Labels: map[string]string{LabelBaseImage: "true"}},
	}); err != nil {
		return fmt.Errorf("docker: commit base image %s: %w", c.baseImage, err)
	}
	return nil
}

// awaitContainer starts a stopped one-shot container and returns its
// exit code, selected against the wait result, the wait error and the
// context deadline. WaitConditionNextExit is required: a created
// container is already not-running, so that condition would resolve
// before the start.
func awaitContainer(ctx context.Context, api *client.Client, id string) (int64, error) {
	wait := api.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := api.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return -1, fmt.Errorf("docker: start container %s: %w", id, err)
	}
	select {
	case res := <-wait.Result:
		if res.Error != nil {
			return -1, fmt.Errorf("docker: wait container %s: %s", id, res.Error.Message)
		}
		return res.StatusCode, nil
	case err := <-wait.Error:
		return -1, fmt.Errorf("docker: wait container %s: %w", id, err)
	case <-ctx.Done():
		return -1, fmt.Errorf("docker: wait container %s: %w", id, ctx.Err())
	}
}

// apkLogTail returns the demultiplexed log tail of a failed install.
func (c *Client) apkLogTail(ctx context.Context, id string) string {
	logs, err := c.api.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       "40",
	})
	if err != nil {
		return ""
	}
	defer func() { _ = logs.Close() }()
	var tail bytes.Buffer
	_, _ = stdcopy.StdCopy(&tail, &tail, logs)
	return tail.String()
}
