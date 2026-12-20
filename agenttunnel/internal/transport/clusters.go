package transport

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/clusters"
)

// clusterRPC serves the cluster.* RPC family the Clusters page and the cluster
// tool call.
func (d *Dispatcher) clusterRPC(ctx context.Context, req Request) (any, error) {
	if d.clusters == nil {
		return nil, errors.New("Kubernetes clusters are unavailable")
	}
	switch req.Method {
	case "cluster.list":
		var p struct {
			Refresh bool `json:"refresh"`
		}
		if err := decode(req.Params, &p); err != nil {
			return nil, err
		}
		return d.clusters.Inventory(ctx, p.Refresh)

	case "cluster.sync":
		if err := d.clusters.Sync(ctx); err != nil {
			return nil, err
		}
		return d.clusters.Inventory(ctx, true)

	case "cluster.overview":
		var p struct {
			Cluster string `json:"cluster"`
		}
		if err := decode(req.Params, &p); err != nil {
			return nil, err
		}
		return d.clusters.Overview(ctx, p.Cluster)

	case "cluster.resources":
		var p struct {
			Cluster       string `json:"cluster"`
			Resource      string `json:"resource"`
			Namespace     string `json:"namespace"`
			AllNamespaces bool   `json:"allNamespaces"`
		}
		if err := decode(req.Params, &p); err != nil {
			return nil, err
		}
		return d.clusters.Resources(ctx, p.Cluster, p.Resource, p.Namespace, p.AllNamespaces)

	case "cluster.resource", "cluster.describe":
		var p struct {
			Cluster   string `json:"cluster"`
			Resource  string `json:"resource"`
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		}
		if err := decode(req.Params, &p); err != nil {
			return nil, err
		}
		if req.Method == "cluster.describe" {
			text, err := d.clusters.Describe(ctx, p.Cluster, p.Resource, p.Name, p.Namespace)
			if err != nil {
				return nil, err
			}
			return map[string]any{"text": text}, nil
		}
		return d.clusters.ResourceYAML(ctx, p.Cluster, p.Resource, p.Name, p.Namespace)

	case "cluster.logs":
		var p struct {
			Cluster   string `json:"cluster"`
			Pod       string `json:"pod"`
			Namespace string `json:"namespace"`
			Container string `json:"container"`
			Tail      int    `json:"tail"`
		}
		if err := decode(req.Params, &p); err != nil {
			return nil, err
		}
		return d.clusters.Logs(ctx, p.Cluster, p.Pod, p.Namespace, p.Container, p.Tail)

	case "cluster.context":
		var p clusters.ContextRequest
		if err := decode(req.Params, &p); err != nil {
			return nil, err
		}
		return d.clusters.Context(ctx, p)

	case "cluster.kubectl":
		var p struct {
			Cluster    string `json:"cluster"`
			Command    string `json:"command"`
			TimeoutSec int    `json:"timeoutSec"`
		}
		if err := decode(req.Params, &p); err != nil {
			return nil, err
		}
		return d.clusters.Kubectl(ctx, p.Cluster, p.Command, time.Duration(p.TimeoutSec)*time.Second)
	}
	return nil, fmt.Errorf("unknown cluster method %q", req.Method)
}

// clusterToolReply is what `atd tool cluster` prints. ExitCode matters for
// the kubectl action; the other actions leave it zero.
type clusterToolReply struct {
	Text      string `json:"text"`
	ExitCode  int    `json:"exitCode"`
	Truncated bool   `json:"truncated,omitempty"`
	TimedOut  bool   `json:"timedOut,omitempty"`
}

// handleClusterCall serves the cluster tool for any agent in a thread.
func (s *Server) handleClusterCall(w http.ResponseWriter, r *http.Request, req toolCallRequest) {
	svc := s.disp.clusters
	if svc == nil {
		http.Error(w, "Kubernetes clusters are unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "list"
	}
	cluster := strings.TrimSpace(req.Cluster)
	if cluster == "" && action != "list" {
		http.Error(w, "cluster is required", http.StatusBadRequest)
		return
	}
	var reply clusterToolReply
	var err error
	resource := strings.TrimSpace(req.Resource)
	objectName := strings.TrimSpace(req.Name)
	namespace := strings.TrimSpace(req.Namespace)
	switch action {
	case "list":
		var inv clusters.Inventory
		inv, err = svc.Inventory(ctx, true)
		if err == nil {
			reply.Text = renderClusterList(inv)
		}
	case "overview":
		var ov clusters.ClusterOverview
		ov, err = svc.Overview(ctx, cluster)
		if err == nil {
			reply.Text = renderClusterOverview(ov)
		}
	case "resources":
		var list clusters.ResourceList
		list, err = svc.Resources(ctx, cluster, resource, namespace, req.AllNamespaces)
		if err == nil {
			reply.Text = renderResourceList(list)
		}
	case "describe":
		reply.Text, err = svc.Describe(ctx, cluster, resource, objectName, namespace)
	case "yaml":
		var view clusters.ObjectView
		view, err = svc.ResourceYAML(ctx, cluster, resource, objectName, namespace)
		if err == nil {
			reply.Text = view.YAML
		}
	case "logs":
		var view clusters.LogView
		view, err = svc.Logs(ctx, cluster, objectName, namespace, strings.TrimSpace(req.Container), req.Tail)
		if err == nil {
			reply.Text = view.Logs
			reply.Truncated = view.Truncated
		}
	case "kubectl":
		var view clusters.KubectlView
		view, err = svc.Kubectl(ctx, cluster, req.Command, time.Duration(req.TimeoutSec)*time.Second)
		if err == nil {
			reply.Text = view.Output
			reply.ExitCode = view.ExitCode
			reply.Truncated = view.Truncated
			reply.TimedOut = view.TimedOut
		}
	default:
		http.Error(w, fmt.Sprintf("unknown cluster action %q; use list, overview, resources, describe, yaml, logs or kubectl", action), http.StatusBadRequest)
		return
	}
	if err != nil {
		writeClusterToolError(w, err)
		return
	}
	s.disp.auditLog("tool", map[string]any{
		"kind": req.Kind, "action": action, "cluster": cluster, "resource": resource,
		"namespace": namespace, "agentId": string(req.AgentID), "threadId": string(req.ThreadID),
	})
	writeToolJSON(w, reply)
}

func writeClusterToolError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	msg := err.Error()
	for _, bad := range []string{
		"required", "invalid", "unknown cluster", "not available through the cluster tool",
		"not allowed", "must start with", "tsh kube login", "has no usable kubeconfig context",
		"tsh is not installed", "kubectl is not installed",
	} {
		if strings.Contains(msg, bad) {
			status = http.StatusBadRequest
			break
		}
	}
	http.Error(w, msg, status)
}

func renderClusterList(inv clusters.Inventory) string {
	var b strings.Builder
	t := inv.Teleport
	switch {
	case !t.Available:
		fmt.Fprintf(&b, "Teleport: unavailable — %s\n", t.Message)
	case t.LoggedIn:
		fmt.Fprintf(&b, "Teleport: logged in as %s at %s", t.User, t.Proxy)
		if t.Cluster != "" {
			fmt.Fprintf(&b, " (cluster %s)", t.Cluster)
		}
		if t.ValidUntil != "" {
			fmt.Fprintf(&b, ", certificate valid until %s", t.ValidUntil)
		}
		b.WriteString("\n")
		if t.SyncedAt != "" {
			fmt.Fprintf(&b, "Teleport kubeconfig synced: %s\n", t.SyncedAt)
		} else {
			b.WriteString("Teleport kubeconfig: not synced yet (run Sync Teleport or tsh kube login)\n")
		}
		if t.Message != "" {
			fmt.Fprintf(&b, "Teleport note: %s\n", t.Message)
		}
	default:
		fmt.Fprintf(&b, "Teleport: %s\n", t.Message)
	}
	if len(inv.Clusters) == 0 {
		b.WriteString("\nNo Kubernetes clusters found.\n")
		return b.String()
	}
	b.WriteString("\n")
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSOURCE\tACCESS\tTELEPORT\tPROXY\tLABELS")
	for _, c := range inv.Clusters {
		access := "yes"
		if !c.Accessible {
			access = "no"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			cell(c.Name), c.Source, access, cell(c.Teleport), cell(c.Proxy), cell(formatLabels(c.Labels)))
	}
	_ = tw.Flush()
	for _, c := range inv.Clusters {
		if !c.Accessible && c.Hint != "" {
			fmt.Fprintf(&b, "\n%s: %s", c.Name, c.Hint)
		}
	}
	b.WriteString("\n")
	return b.String()
}

func renderClusterOverview(ov clusters.ClusterOverview) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Cluster: %s (%s", ov.Cluster, ov.Source)
	if ov.Teleport != "" {
		fmt.Fprintf(&b, ", Teleport %s", ov.Teleport)
	}
	if ov.Proxy != "" {
		fmt.Fprintf(&b, " via %s", ov.Proxy)
	}
	b.WriteString(")\n")
	if ov.Version != "" {
		fmt.Fprintf(&b, "Version: %s\n", ov.Version)
	}
	fmt.Fprintf(&b, "Nodes: %d total, %d ready, %d not ready\n", ov.Nodes.Total, ov.Nodes.Ready, ov.Nodes.NotReady)
	fmt.Fprintf(&b, "Pods: %d total — running %d, pending %d, failed %d, succeeded %d",
		ov.Pods.Total, ov.Pods.Running, ov.Pods.Pending, ov.Pods.Failed, ov.Pods.Succeeded)
	if ov.Pods.Unknown > 0 {
		fmt.Fprintf(&b, ", unknown %d", ov.Pods.Unknown)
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
	fmt.Fprintf(&b, "Workloads: %d total", ov.WorkloadsTotal)
	var statuses []string
	for _, st := range []string{"healthy", "progressing", "degraded", "paused", "complete", "failed", "running", "pending", "scaled"} {
		if n := counts[st]; n > 0 {
			statuses = append(statuses, fmt.Sprintf("%d %s", n, st))
		}
	}
	if len(statuses) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(statuses, ", "))
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "Services: %d, Ingresses: %d\n", ov.Services, ov.Ingresses)

	if len(ov.NodeList) > 0 {
		b.WriteString("\nNodes:\n")
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSTATUS\tCPU\tMEMORY\tVERSION\tIP")
		for i, n := range ov.NodeList {
			if i >= 40 {
				fmt.Fprintf(tw, "... %d more\n", len(ov.NodeList)-i)
				break
			}
			status := "Ready"
			if !n.Ready {
				status = "NotReady"
			}
			if n.Unschedulable {
				status += " (cordoned)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
				cell(n.Name), status, cell(n.CPU), cell(n.Memory), cell(n.Version), cell(n.IP))
		}
		_ = tw.Flush()
	}

	if len(ov.Namespaces) > 0 {
		b.WriteString("\nNamespaces:\n")
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSTATUS\tPODS\tWORKLOADS\tISSUES")
		for i, ns := range ov.Namespaces {
			if i >= 40 {
				fmt.Fprintf(tw, "... %d more\n", len(ov.Namespaces)-i)
				break
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\n", cell(ns.Name), cell(ns.Status), ns.Pods, ns.Workloads, ns.Issues)
		}
		_ = tw.Flush()
	}

	var attention []clusters.WorkloadSummary
	for _, w := range ov.Workloads {
		switch w.Status {
		case "degraded", "progressing", "paused", "failed":
			attention = append(attention, w)
		}
	}
	if len(attention) > 0 {
		b.WriteString("\nWorkloads needing attention:\n")
		for i, w := range attention {
			if i >= 30 {
				fmt.Fprintf(&b, "... %d more\n", len(attention)-i)
				break
			}
			fmt.Fprintf(&b, "  %s %s/%s: %d/%d ready (%s)\n", w.Kind, w.Namespace, w.Name, w.Ready, w.Desired, w.Status)
		}
	}

	if len(ov.Problems) > 0 {
		fmt.Fprintf(&b, "\nProblem pods (%d):\n", ov.ProblemsTotal)
		for i, p := range ov.Problems {
			if i >= 30 {
				fmt.Fprintf(&b, "  ... %d more\n", len(ov.Problems)-i)
				break
			}
			fmt.Fprintf(&b, "  %s/%s: %s (%s", p.Namespace, p.Name, p.Phase, p.Reason)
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
		b.WriteString("\nRecent warning events:\n")
		for i, e := range ov.Warnings {
			if i >= 15 {
				fmt.Fprintf(&b, "  ... %d more\n", len(ov.Warnings)-i)
				break
			}
			target := strings.Trim(e.Kind+"/"+e.Name, "/")
			fmt.Fprintf(&b, "  [%s] %s %s: %s", e.Namespace, target, e.Reason, cell(e.Message))
			if e.Count > 1 {
				fmt.Fprintf(&b, " (x%d)", e.Count)
			}
			b.WriteString("\n")
		}
	}

	if len(ov.Errors) > 0 {
		b.WriteString("\nPartial errors:\n")
		keys := make([]string, 0, len(ov.Errors))
		for k := range ov.Errors {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "  %s: %s\n", k, ov.Errors[k])
		}
	}
	return b.String()
}

func renderResourceList(list clusters.ResourceList) string {
	var b strings.Builder
	scope := "across all namespaces"
	if list.Namespace != "" {
		scope = "in namespace " + list.Namespace
	}
	fmt.Fprintf(&b, "Cluster: %s — %s %s (%d)\n", list.Cluster, list.Resource, scope, list.Total)
	if len(list.Rows) == 0 {
		b.WriteString("(no matching resources)\n")
		return b.String()
	}
	hasNS := false
	for _, r := range list.Rows {
		if r.Namespace != "" {
			hasNS = true
			break
		}
	}
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	if hasNS {
		fmt.Fprintln(tw, "NAMESPACE\tNAME\tSTATUS\tDETAIL")
	} else {
		fmt.Fprintln(tw, "NAME\tSTATUS\tDETAIL")
	}
	for _, r := range list.Rows {
		status := r.Status
		if status == "" {
			status = r.Kind
		}
		if hasNS {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", cell(r.Namespace), cell(r.Name), cell(status), cell(r.Detail))
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", cell(r.Name), cell(status), cell(r.Detail))
		}
	}
	_ = tw.Flush()
	if list.Truncated {
		fmt.Fprintf(&b, "(showing %d of %d; narrow with --namespace)\n", len(list.Rows), list.Total)
	}
	return b.String()
}

func formatLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+labels[k])
	}
	return strings.Join(parts, ",")
}

func cell(s string) string {
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}
