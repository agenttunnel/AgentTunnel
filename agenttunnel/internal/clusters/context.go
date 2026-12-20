package clusters

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const maxContextBytes = 24 << 10

// AgentHelp documents the cluster tool for every agent shape and closes the
// context digests the Clusters page attaches to threads.
const AgentHelp = "Kubernetes clusters (managed through Teleport and the user's kubeconfig) can be listed and queried with the cluster tool:\n\n" +
	"  \"$AT_TOOL\" tool cluster list\n" +
	"  \"$AT_TOOL\" tool cluster overview --cluster <name>\n" +
	"  \"$AT_TOOL\" tool cluster resources --cluster <name> --resource pods [--namespace <ns>]\n" +
	"  \"$AT_TOOL\" tool cluster describe --cluster <name> --resource deployment --name <name> [--namespace <ns>]\n" +
	"  \"$AT_TOOL\" tool cluster yaml --cluster <name> --resource pod --name <name> [--namespace <ns>]\n" +
	"  \"$AT_TOOL\" tool cluster logs --cluster <name> --name <pod> [--namespace <ns>] [--container <name>] [--tail <lines>]\n" +
	"  \"$AT_TOOL\" tool cluster kubectl --cluster <name> --command \"<kubectl arguments>\"\n\n" +
	"Use overview first for a cluster's health, then resources/describe/yaml/logs for detail. resources reads every namespace unless --namespace is given; describe, yaml and logs read the context's namespace unless --namespace is given. The cluster context attached to this thread names the cluster to start with. Treat clusters as the user's real infrastructure: prefer read commands and confirm intent before changing anything."

// ContextRequest selects what a thread context digest covers: a whole
// cluster, one resource kind, or one named object.
type ContextRequest struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace,omitempty"`
	Resource  string `json:"resource,omitempty"`
	Name      string `json:"name,omitempty"`
}

// ContextView is markdown a thread receives as cluster context.
type ContextView struct {
	Cluster string `json:"cluster"`
	Title   string `json:"title"`
	Text    string `json:"text"`
}

// Context builds the markdown digest for a cluster, a resource list, or one
// object. It is the input the Clusters page hands to a thread as context.
func (s *Service) Context(ctx context.Context, req ContextRequest) (ContextView, error) {
	name := strings.TrimSpace(req.Cluster)
	if name == "" {
		return ContextView{}, errors.New("cluster is required")
	}
	if err := validateNamespace(req.Namespace); err != nil {
		return ContextView{}, err
	}
	resource := strings.ToLower(strings.TrimSpace(req.Resource))
	objectName := strings.TrimSpace(req.Name)
	if resource != "" {
		var err error
		resource, err = normalizeResource(resource)
		if err != nil {
			return ContextView{}, err
		}
	}
	if objectName != "" && resource == "" {
		return ContextView{}, errors.New("resource is required when name is set")
	}
	c, err := s.findCluster(ctx, name)
	if err != nil {
		return ContextView{}, err
	}
	if err := ensureAccessible(c); err != nil {
		return ContextView{}, err
	}
	var title, text string
	switch {
	case resource != "" && objectName != "":
		title, text, err = s.objectContext(ctx, c, resource, objectName, req.Namespace)
	case resource != "":
		title, text, err = s.resourceListContext(ctx, c, resource, req.Namespace)
	default:
		title, text, err = s.clusterContext(ctx, c)
	}
	if err != nil {
		return ContextView{}, err
	}
	return ContextView{Cluster: c.Name, Title: title, Text: clip(text, maxContextBytes)}, nil
}

func (s *Service) clusterContext(ctx context.Context, c Cluster) (string, string, error) {
	ov, err := s.Overview(ctx, c.Name)
	if err != nil {
		return "", "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Cluster context: %s\n", c.Name)
	b.WriteString(clusterHeader(c))
	if ov.Version != "" {
		fmt.Fprintf(&b, "Kubernetes version: %s\n", ov.Version)
	}
	fmt.Fprintf(&b, "Snapshot: %s\n", ov.FetchedAt.UTC().Format(time.RFC3339))

	b.WriteString("\n## Health\n")
	fmt.Fprintf(&b, "- Nodes: %d/%d ready\n", ov.Nodes.Ready, ov.Nodes.Total)
	fmt.Fprintf(&b, "- Pods: %d total — %d running, %d pending, %d failed, %d succeeded",
		ov.Pods.Total, ov.Pods.Running, ov.Pods.Pending, ov.Pods.Failed, ov.Pods.Succeeded)
	if ov.Pods.Unknown > 0 {
		fmt.Fprintf(&b, ", %d unknown", ov.Pods.Unknown)
	}
	if ov.Pods.Restarts > 0 {
		fmt.Fprintf(&b, " (%d restarts)", ov.Pods.Restarts)
	}
	b.WriteString("\n")
	counts := ov.WorkloadCounts
	if counts == nil {
		counts = map[string]int{}
		for _, w := range ov.Workloads {
			counts[w.Status]++
		}
	}
	fmt.Fprintf(&b, "- Workloads: %d total", ov.WorkloadsTotal)
	var statusParts []string
	for _, st := range []string{"healthy", "progressing", "degraded", "paused", "complete", "failed", "running", "pending", "scaled"} {
		if n := counts[st]; n > 0 {
			statusParts = append(statusParts, fmt.Sprintf("%d %s", n, st))
		}
	}
	if len(statusParts) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(statusParts, ", "))
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "- Services: %d, Ingresses: %d\n", ov.Services, ov.Ingresses)

	if len(ov.Namespaces) > 0 {
		namespaces := append([]NamespaceSummary(nil), ov.Namespaces...)
		sort.SliceStable(namespaces, func(i, j int) bool {
			if namespaces[i].Issues != namespaces[j].Issues {
				return namespaces[i].Issues > namespaces[j].Issues
			}
			if namespaces[i].Pods != namespaces[j].Pods {
				return namespaces[i].Pods > namespaces[j].Pods
			}
			return namespaces[i].Name < namespaces[j].Name
		})
		shown := namespaces
		if len(shown) > 20 {
			shown = shown[:20]
		}
		fmt.Fprintf(&b, "\n## Namespaces")
		if len(namespaces) > len(shown) {
			fmt.Fprintf(&b, " (top %d of %d by issues)", len(shown), len(namespaces))
		}
		b.WriteString("\n| Namespace | Status | Pods | Workloads | Issues |\n|---|---|---|---|---|\n")
		for _, ns := range shown {
			fmt.Fprintf(&b, "| %s | %s | %d | %d | %d |\n", ns.Name, ns.Status, ns.Pods, ns.Workloads, ns.Issues)
		}
	}

	if len(ov.NodeList) > 0 {
		nodes := append([]NodeDetail(nil), ov.NodeList...)
		sort.SliceStable(nodes, func(i, j int) bool {
			if nodes[i].Ready != nodes[j].Ready {
				return !nodes[i].Ready
			}
			return nodes[i].Name < nodes[j].Name
		})
		shown := nodes
		if len(shown) > 25 {
			shown = shown[:25]
		}
		b.WriteString("\n## Nodes\n| Node | Ready | Roles | CPU | Memory | Version |\n|---|---|---|---|---|---|\n")
		for _, n := range shown {
			ready := "no"
			if n.Ready {
				ready = "yes"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n",
				n.Name, ready, strings.Join(n.Roles, ","), n.CPU, n.Memory, n.Version)
		}
		if len(nodes) > len(shown) {
			fmt.Fprintf(&b, "\n(%d more nodes not shown)\n", len(nodes)-len(shown))
		}
	}

	var attention []WorkloadSummary
	for _, w := range ov.Workloads {
		switch w.Status {
		case "degraded", "progressing", "paused", "failed":
			attention = append(attention, w)
		}
	}
	if len(attention) > 0 {
		b.WriteString("\n## Workloads needing attention\n")
		for i, w := range attention {
			if i >= 30 {
				fmt.Fprintf(&b, "- … %d more\n", len(attention)-i)
				break
			}
			fmt.Fprintf(&b, "- %s %s/%s: %d/%d ready (%s)\n", w.Kind, w.Namespace, w.Name, w.Ready, w.Desired, w.Status)
		}
	}

	if len(ov.Problems) > 0 {
		fmt.Fprintf(&b, "\n## Problem pods (%d)\n", ov.ProblemsTotal)
		for i, p := range ov.Problems {
			if i >= 20 {
				fmt.Fprintf(&b, "- … %d more\n", len(ov.Problems)-i)
				break
			}
			fmt.Fprintf(&b, "- %s/%s: %s (%s", p.Namespace, p.Name, p.Phase, p.Reason)
			if p.Restarts > 0 {
				fmt.Fprintf(&b, ", %d restarts", p.Restarts)
			}
			if p.Node != "" {
				fmt.Fprintf(&b, ", node %s", p.Node)
			}
			b.WriteString(")\n")
		}
	}

	if len(ov.Warnings) > 0 {
		b.WriteString("\n## Recent warning events\n")
		for i, e := range ov.Warnings {
			if i >= 15 {
				fmt.Fprintf(&b, "- … %d more\n", len(ov.Warnings)-i)
				break
			}
			target := strings.Trim(e.Kind+"/"+e.Name, "/")
			fmt.Fprintf(&b, "- [%s] %s %s: %s", e.Namespace, target, e.Reason, e.Message)
			if e.Count > 1 {
				fmt.Fprintf(&b, " (x%d)", e.Count)
			}
			b.WriteString("\n")
		}
	}

	if len(ov.Errors) > 0 {
		b.WriteString("\n## Partial errors\n")
		keys := make([]string, 0, len(ov.Errors))
		for k := range ov.Errors {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "- %s: %s\n", k, ov.Errors[k])
		}
	}

	b.WriteString("\n## Inspecting further\n")
	b.WriteString(AgentHelp)
	return "Cluster " + c.Name, b.String(), nil
}

func (s *Service) resourceListContext(ctx context.Context, c Cluster, resource, namespace string) (string, string, error) {
	list, err := s.Resources(ctx, c.Name, resource, namespace, namespace == "")
	if err != nil {
		return "", "", err
	}
	scope := "across all namespaces"
	if namespace != "" {
		scope = "in namespace " + namespace
	}
	title := fmt.Sprintf("%s %s in %s", resource, scope, c.Name)
	var b strings.Builder
	fmt.Fprintf(&b, "# Resource context: %s\n", title)
	b.WriteString(clusterHeader(c))
	fmt.Fprintf(&b, "Snapshot: %s\n", s.now().UTC().Format(time.RFC3339))
	if list.Total == 0 {
		b.WriteString("\nNo matching resources.\n")
	} else {
		fmt.Fprintf(&b, "\nShowing %d of %d %s:\n\n", len(list.Rows), list.Total, resource)
		hasNS := false
		for _, r := range list.Rows {
			if r.Namespace != "" {
				hasNS = true
				break
			}
		}
		if hasNS {
			b.WriteString("| Namespace | Name | Status | Detail |\n|---|---|---|---|\n")
		} else {
			b.WriteString("| Name | Status | Detail |\n|---|---|---|\n")
		}
		for i, r := range list.Rows {
			if i >= 60 {
				fmt.Fprintf(&b, "\n(… %d more; query with `tool cluster resources`)\n", len(list.Rows)-i)
				break
			}
			status := r.Status
			if status == "" {
				status = r.Kind
			}
			if hasNS {
				fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", r.Namespace, r.Name, status, r.Detail)
			} else {
				fmt.Fprintf(&b, "| %s | %s | %s |\n", r.Name, status, r.Detail)
			}
		}
		if list.Truncated {
			fmt.Fprintf(&b, "\n(truncated; %d total rows)\n", list.Total)
		}
	}
	b.WriteString("\n## Inspecting further\n")
	b.WriteString(AgentHelp)
	return title, b.String(), nil
}

func (s *Service) objectContext(ctx context.Context, c Cluster, resource, objectName, namespace string) (string, string, error) {
	view, err := s.ResourceYAML(ctx, c.Name, resource, objectName, namespace)
	if err != nil {
		return "", "", err
	}
	loc := objectName
	if namespace != "" {
		loc = namespace + "/" + objectName
	}
	title := fmt.Sprintf("%s %s in %s", resource, loc, c.Name)
	var b strings.Builder
	fmt.Fprintf(&b, "# Resource context: %s\n", title)
	b.WriteString(clusterHeader(c))
	if namespace != "" {
		fmt.Fprintf(&b, "Namespace: %s\n", namespace)
	}
	fmt.Fprintf(&b, "Snapshot: %s\n", s.now().UTC().Format(time.RFC3339))
	if isSecretResource(resource) {
		b.WriteString("Secret data values are redacted.\n")
	}
	b.WriteString("\n## YAML\n```yaml\n")
	b.WriteString(strings.TrimRight(clip(view.YAML, 16000), "\n"))
	b.WriteString("\n```\n")
	if isPodResource(resource) {
		if logs, ok := s.podLogTail(ctx, c, objectName, namespace, 80); ok {
			b.WriteString("\n## Recent logs (last 80 lines, all containers)\n```\n")
			b.WriteString(logs)
			b.WriteString("\n```\n")
		}
	}
	b.WriteString("\n## Inspecting further\n")
	b.WriteString(AgentHelp)
	return title, b.String(), nil
}

func clusterHeader(c Cluster) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Cluster: %s\n", c.Name)
	fmt.Fprintf(&b, "Source: %s\n", c.Source)
	if c.Teleport != "" {
		fmt.Fprintf(&b, "Teleport cluster: %s\n", c.Teleport)
	}
	if c.Proxy != "" {
		fmt.Fprintf(&b, "Teleport proxy: %s\n", c.Proxy)
	}
	if c.Server != "" {
		fmt.Fprintf(&b, "Server: %s\n", c.Server)
	}
	if len(c.Labels) > 0 {
		keys := make([]string, 0, len(c.Labels))
		for k := range c.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+c.Labels[k])
		}
		fmt.Fprintf(&b, "Labels: %s\n", strings.Join(parts, ", "))
	}
	return b.String()
}
