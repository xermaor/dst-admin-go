package container

import (
	"context"
	"dst-admin-go/internal/pkg/validate"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

const (
	labelCluster = "dst-admin.cluster"
	labelLevel   = "dst-admin.level"
)

// Runner abstracts docker CLI execution for tests and alternative engines.
type Runner interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	return cmd.CombinedOutput()
}

type Container struct {
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Status  string `json:"status"`
	Cluster string `json:"cluster"`
	Level   string `json:"level"`
}

type Status struct {
	Available     bool        `json:"available"`
	Reason        string      `json:"reason,omitempty"`
	EngineVersion string      `json:"engineVersion,omitempty"`
	Containers    []Container `json:"containers"`
}

type Runtime struct {
	runner Runner
}

func NewRuntime() *Runtime {
	return &Runtime{runner: execRunner{}}
}

// SetRunner replaces the docker CLI runner (used by tests).
func (r *Runtime) SetRunner(runner Runner) {
	if runner != nil {
		r.runner = runner
	}
}

func (r *Runtime) output(ctx context.Context, args ...string) (string, error) {
	out, err := r.runner.Run(ctx, args...)
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("docker %s 失败: %w: %s", args[0], err, text)
		}
		return "", fmt.Errorf("docker %s 失败: %w", args[0], err)
	}
	return text, nil
}

func parseLabels(raw string) map[string]string {
	labels := map[string]string{}
	for _, pair := range strings.Split(raw, ",") {
		if pair == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		labels[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return labels
}

func parseContainers(output string) []Container {
	result := []Container{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, "|")
		if len(fields) < 5 {
			continue
		}
		labels := parseLabels(fields[4])
		result = append(result, Container{
			Name:    strings.TrimSpace(fields[0]),
			Image:   strings.TrimSpace(fields[1]),
			State:   strings.ToLower(strings.TrimSpace(fields[2])),
			Status:  strings.TrimSpace(fields[3]),
			Cluster: labels[labelCluster],
			Level:   labels[labelLevel],
		})
	}
	return result
}

func (r *Runtime) version(ctx context.Context) (string, error) {
	return r.output(ctx, "version", "--format", "{{.Server.Version}}")
}

func (r *Runtime) List(ctx context.Context, clusterName string) ([]Container, error) {
	clusterName = strings.TrimSpace(clusterName)
	args := []string{"ps", "-a", "--format", "{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Labels}}"}
	if clusterName != "" {
		if !validate.DisplayName(clusterName) {
			return nil, errors.New("无效的集群名称")
		}
		args = append(args, "--filter", "label="+labelCluster+"="+clusterName)
	} else {
		args = append(args, "--filter", "label="+labelCluster)
	}
	out, err := r.output(ctx, args...)
	if err != nil {
		return nil, err
	}
	containers := parseContainers(out)
	filtered := containers[:0]
	for _, c := range containers {
		if c.Cluster == "" {
			continue
		}
		if clusterName != "" && c.Cluster != clusterName {
			continue
		}
		filtered = append(filtered, c)
	}
	return filtered, nil
}

func (r *Runtime) Status(ctx context.Context, clusterName string) Status {
	status := Status{Containers: []Container{}}
	version, err := r.version(ctx)
	if err != nil {
		status.Available = false
		status.Reason = truncate(err.Error(), 512)
		return status
	}
	status.Available = true
	status.EngineVersion = version
	list, err := r.List(ctx, clusterName)
	if err != nil {
		status.Reason = truncate(err.Error(), 512)
		return status
	}
	status.Containers = list
	return status
}

func (r *Runtime) find(ctx context.Context, clusterName, levelName string) (Container, error) {
	if !validate.SafeName(clusterName) || !validate.SafeName(levelName) {
		return Container{}, errors.New("无效的集群或世界名称")
	}
	list, err := r.List(ctx, clusterName)
	if err != nil {
		return Container{}, err
	}
	for _, c := range list {
		if c.Level == levelName {
			return c, nil
		}
	}
	// Fall back to conventional container name suffix when the level label is absent.
	suffix := "-" + levelName
	for _, c := range list {
		if c.Level == "" && strings.HasSuffix(c.Name, suffix) {
			return c, nil
		}
	}
	return Container{}, fmt.Errorf("未找到世界 %s 对应的容器", levelName)
}

func (r *Runtime) action(ctx context.Context, clusterName, levelName, action string) error {
	c, err := r.find(ctx, clusterName, levelName)
	if err != nil {
		return err
	}
	if _, err := r.output(ctx, action, c.Name); err != nil {
		return err
	}
	return nil
}

func (r *Runtime) Start(ctx context.Context, clusterName, levelName string) error {
	return r.action(ctx, clusterName, levelName, "start")
}

func (r *Runtime) Stop(ctx context.Context, clusterName, levelName string) error {
	return r.action(ctx, clusterName, levelName, "stop")
}

func (r *Runtime) Restart(ctx context.Context, clusterName, levelName string) error {
	return r.action(ctx, clusterName, levelName, "restart")
}

func (r *Runtime) Logs(ctx context.Context, clusterName, levelName string, tail int) (string, error) {
	if tail <= 0 {
		tail = 100
	}
	if tail > 1000 {
		tail = 1000
	}
	c, err := r.find(ctx, clusterName, levelName)
	if err != nil {
		return "", err
	}
	out, err := r.output(ctx, "logs", "--tail", strconv.Itoa(tail), c.Name)
	if err != nil {
		return "", err
	}
	if len(out) > 1<<20 {
		out = out[len(out)-(1<<20):]
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
