package clusters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ClusterOverview is the health summary of one cluster for the Clusters page
// and the thread context digest.
type ClusterOverview struct {
	Cluster            string             `json:"cluster"`
	Source             string             `json:"source"`
	Teleport           string             `json:"teleportCluster,omitempty"`
	Proxy              string             `json:"proxy,omitempty"`
	Server             string             `json:"server,omitempty"`
	Version            string             `json:"version,omitempty"`
	FetchedAt          time.Time          `json:"fetchedAt"`
	Namespaces         []NamespaceSummary `json:"namespaces"`
	Nodes              NodeStats          `json:"nodes"`
	NodeList           []NodeDetail       `json:"nodeList"`
	Pods               PodStats           `json:"pods"`
	Workloads          []WorkloadSummary  `json:"workloads"`
	WorkloadsTotal     int                `json:"workloadsTotal"`
	WorkloadCounts     map[string]int     `json:"workloadCounts,omitempty"`
	WorkloadsTruncated bool               `json:"workloadsTruncated,omitempty"`
	Services           int                `json:"services"`
	Ingresses          int                `json:"ingresses"`
	Warnings           []EventSummary     `json:"warnings"`
	Problems           []PodIssue         `json:"problems"`
	ProblemsTotal      int                `json:"problemsTotal"`
	Errors             map[string]string  `json:"errors,omitempty"`
}

// NodeStats counts nodes by readiness.
type NodeStats struct {
	Total    int `json:"total"`
	Ready    int `json:"ready"`
	NotReady int `json:"notReady"`
}

// PodStats counts pods by phase and their restarts.
type PodStats struct {
	Total     int `json:"total"`
	Running   int `json:"running"`
	Pending   int `json:"pending"`
	Failed    int `json:"failed"`
	Succeeded int `json:"succeeded"`
	Unknown   int `json:"unknown"`
	Restarts  int `json:"restarts"`
}

// NamespaceSummary counts what sits in one namespace.
type NamespaceSummary struct {
	Name      string `json:"name"`
	Status    string `json:"status,omitempty"`
	Pods      int    `json:"pods"`
	Workloads int    `json:"workloads"`
	Issues    int    `json:"issues"`
}

// NodeDetail is one node row.
type NodeDetail struct {
	Name          string   `json:"name"`
	Ready         bool     `json:"ready"`
	Roles         []string `json:"roles,omitempty"`
	Version       string   `json:"version,omitempty"`
	CPU           string   `json:"cpu,omitempty"`
	Memory        string   `json:"memory,omitempty"`
	IP            string   `json:"ip,omitempty"`
	Unschedulable bool     `json:"unschedulable,omitempty"`
	CreatedAt     string   `json:"createdAt,omitempty"`
}

// WorkloadSummary is one deployment, stateful set, daemon set or job.
type WorkloadSummary struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Ready     int    `json:"ready"`
	Desired   int    `json:"desired"`
	Available int    `json:"available,omitempty"`
	// Status is one of: healthy, progressing, degraded, paused, scaled, complete, failed, running, pending.
	Status    string `json:"status"`
	CreatedAt string `json:"createdAt,omitempty"`
}

// PodIssue is a pod that is not running cleanly.
type PodIssue struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Phase     string `json:"phase"`
	Reason    string `json:"reason,omitempty"`
	Restarts  int    `json:"restarts"`
	Node      string `json:"node,omitempty"`
}

// EventSummary is one recent warning event.
type EventSummary struct {
	Namespace string `json:"namespace,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Name      string `json:"name,omitempty"`
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	Count     int    `json:"count,omitempty"`
	LastSeen  string `json:"lastSeen,omitempty"`
	Type      string `json:"type,omitempty"`
}

const (
	maxOverviewWorkloads = 300
	maxOverviewProblems  = 100
	maxOverviewWarnings  = 30
)

// Overview reads a cluster's nodes, namespaces, workloads, pods, events and
// version. The four kubectl calls run in parallel; partial failures land in
// Errors while a cluster that answers neither core call returns an error.
func (s *Service) Overview(ctx context.Context, clusterName string) (ClusterOverview, error) {
	c, err := s.findCluster(ctx, clusterName)
	if err != nil {
		return ClusterOverview{}, err
	}
	if err := ensureAccessible(c); err != nil {
		return ClusterOverview{}, err
	}
	type result struct {
		res RunResult
		err error
	}
	calls := []struct {
		key  string
		args []string
	}{
		{"core", []string{"get", "nodes,namespaces", "-o", "json"}},
		{"workloads", []string{"get", "pods,deployments,statefulsets,daemonsets,jobs,services,ingresses", "-A", "-o", "json"}},
		{"events", []string{"get", "events", "-A", "--field-selector", "type=Warning", "-o", "json"}},
		{"version", []string{"version", "-o", "json"}},
	}
	results := make(map[string]result, len(calls))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, call := range calls {
		call := call
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, rerr := s.runKubectl(ctx, c, overviewTimeout, call.args...)
			var outErr error
			switch {
			case rerr != nil && errors.Is(rerr, context.DeadlineExceeded):
				outErr = fmt.Errorf("timed out after %s", overviewTimeout)
			case rerr != nil:
				outErr = rerr
			case res.ExitCode != 0:
				msg := firstLine(res.Stderr)
				if msg == "" {
					msg = firstLine(string(res.Stdout))
				}
				if msg == "" {
					msg = fmt.Sprintf("kubectl exited %d", res.ExitCode)
				}
				outErr = errors.New(msg)
			}
			mu.Lock()
			results[call.key] = result{res: res, err: outErr}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return ClusterOverview{}, err
	}
	core, work := results["core"], results["workloads"]
	if core.err != nil && work.err != nil {
		return ClusterOverview{}, core.err
	}

	ov := ClusterOverview{
		Cluster:    c.Name,
		Source:     c.Source,
		Teleport:   c.Teleport,
		Proxy:      c.Proxy,
		Server:     c.Server,
		FetchedAt:  s.now(),
		Namespaces: []NamespaceSummary{},
		NodeList:   []NodeDetail{},
		Workloads:  []WorkloadSummary{},
		Warnings:   []EventSummary{},
		Problems:   []PodIssue{},
	}
	errs := map[string]string{}
	if core.err != nil {
		errs["nodes/namespaces"] = core.err.Error()
	}
	if work.err != nil {
		errs["workloads"] = work.err.Error()
	}

	nsMap := map[string]*NamespaceSummary{}
	nsOf := func(name string) *NamespaceSummary {
		if name == "" {
			name = "default"
		}
		if ns, ok := nsMap[name]; ok {
			return ns
		}
		ns := &NamespaceSummary{Name: name}
		nsMap[name] = ns
		return ns
	}

	if core.err == nil {
		items, derr := parseList(core.res.Stdout)
		if derr != nil {
			errs["nodes/namespaces"] = derr.Error()
		} else {
			for _, raw := range items {
				switch itemKind(raw) {
				case "Node":
					var n k8sNode
					if json.Unmarshal(raw, &n) == nil && n.Metadata.Name != "" {
						ov.NodeList = append(ov.NodeList, nodeDetail(n))
					}
				case "Namespace":
					var ns k8sNamespace
					if json.Unmarshal(raw, &ns) == nil && ns.Metadata.Name != "" {
						nsOf(ns.Metadata.Name).Status = ns.Status.Phase
					}
				}
			}
		}
	}

	if work.err == nil {
		items, derr := parseList(work.res.Stdout)
		if derr != nil {
			errs["workloads"] = derr.Error()
		} else {
			for _, raw := range items {
				switch itemKind(raw) {
				case "Pod":
					var p k8sPod
					if json.Unmarshal(raw, &p) != nil {
						continue
					}
					phase := p.phase()
					ov.Pods.Total++
					ov.Pods.Restarts += p.restarts()
					switch phase {
					case "Running":
						ov.Pods.Running++
					case "Pending":
						ov.Pods.Pending++
					case "Failed":
						ov.Pods.Failed++
					case "Succeeded":
						ov.Pods.Succeeded++
					default:
						ov.Pods.Unknown++
					}
					ns := nsOf(p.Metadata.Namespace)
					ns.Pods++
					if issue, bad := podIssue(p); bad {
						ov.Problems = append(ov.Problems, issue)
						ns.Issues++
					}
				case "Deployment":
					var d k8sDeployment
					if json.Unmarshal(raw, &d) == nil && d.Metadata.Name != "" {
						ov.Workloads = append(ov.Workloads, deploymentSummary(d))
						nsOf(d.Metadata.Namespace).Workloads++
					}
				case "StatefulSet":
					var st k8sStatefulSet
					if json.Unmarshal(raw, &st) == nil && st.Metadata.Name != "" {
						ov.Workloads = append(ov.Workloads, statefulSetSummary(st))
						nsOf(st.Metadata.Namespace).Workloads++
					}
				case "DaemonSet":
					var ds k8sDaemonSet
					if json.Unmarshal(raw, &ds) == nil && ds.Metadata.Name != "" {
						ov.Workloads = append(ov.Workloads, daemonSetSummary(ds))
						nsOf(ds.Metadata.Namespace).Workloads++
					}
				case "Job":
					var j k8sJob
					if json.Unmarshal(raw, &j) == nil && j.Metadata.Name != "" {
						ov.Workloads = append(ov.Workloads, jobSummary(j))
						nsOf(j.Metadata.Namespace).Workloads++
					}
				case "Service":
					ov.Services++
				case "Ingress":
					ov.Ingresses++
				}
			}
		}
	}

	if ev, ok := results["events"]; ok && ev.err == nil {
		items, derr := parseList(ev.res.Stdout)
		if derr != nil {
			errs["events"] = derr.Error()
		} else {
			for _, raw := range items {
				var e k8sEvent
				if json.Unmarshal(raw, &e) != nil {
					continue
				}
				if e.Type != "" && e.Type != "Warning" {
					continue
				}
				count := e.Count
				if count == 0 && e.Series != nil {
					count = e.Series.Count
				}
				if count == 0 {
					count = 1
				}
				typ := e.Type
				if typ == "" {
					typ = "Warning"
				}
				ov.Warnings = append(ov.Warnings, EventSummary{
					Namespace: e.Metadata.Namespace,
					Kind:      e.InvolvedObject.Kind,
					Name:      e.InvolvedObject.Name,
					Reason:    e.Reason,
					Message:   clip(e.Message, 400),
					Count:     count,
					LastSeen:  e.lastSeen(),
					Type:      typ,
				})
			}
			sort.SliceStable(ov.Warnings, func(i, j int) bool {
				return newerEvent(ov.Warnings[i].LastSeen, ov.Warnings[j].LastSeen)
			})
			if len(ov.Warnings) > maxOverviewWarnings {
				ov.Warnings = ov.Warnings[:maxOverviewWarnings]
			}
		}
	} else if ev.err != nil {
		errs["events"] = ev.err.Error()
	}

	if ver, ok := results["version"]; ok {
		if ver.err != nil {
			errs["version"] = ver.err.Error()
		} else {
			var v struct {
				ServerVersion struct {
					GitVersion string `json:"gitVersion"`
				} `json:"serverVersion"`
				GitVersion string `json:"gitVersion"`
			}
			if json.Unmarshal(ver.res.Stdout, &v) == nil {
				ov.Version = v.ServerVersion.GitVersion
				if ov.Version == "" {
					ov.Version = v.GitVersion
				}
			}
		}
	}

	for _, ns := range nsMap {
		ov.Namespaces = append(ov.Namespaces, *ns)
	}
	sort.Slice(ov.Namespaces, func(i, j int) bool { return ov.Namespaces[i].Name < ov.Namespaces[j].Name })

	ov.Nodes.Total = len(ov.NodeList)
	for _, n := range ov.NodeList {
		if n.Ready {
			ov.Nodes.Ready++
		}
	}
	ov.Nodes.NotReady = ov.Nodes.Total - ov.Nodes.Ready
	sort.Slice(ov.NodeList, func(i, j int) bool { return ov.NodeList[i].Name < ov.NodeList[j].Name })

	ov.WorkloadsTotal = len(ov.Workloads)
	if len(ov.Workloads) > 0 {
		counts := map[string]int{}
		for _, w := range ov.Workloads {
			counts[w.Status]++
		}
		ov.WorkloadCounts = counts
	}
	sort.SliceStable(ov.Workloads, func(i, j int) bool {
		return workloadLess(ov.Workloads[i], ov.Workloads[j])
	})
	if len(ov.Workloads) > maxOverviewWorkloads {
		ov.Workloads = ov.Workloads[:maxOverviewWorkloads]
		ov.WorkloadsTruncated = true
	}

	ov.ProblemsTotal = len(ov.Problems)
	sort.SliceStable(ov.Problems, func(i, j int) bool {
		ri, rj := issueRank(ov.Problems[i].Reason), issueRank(ov.Problems[j].Reason)
		if ri != rj {
			return ri < rj
		}
		if ov.Problems[i].Restarts != ov.Problems[j].Restarts {
			return ov.Problems[i].Restarts > ov.Problems[j].Restarts
		}
		if ov.Problems[i].Namespace != ov.Problems[j].Namespace {
			return ov.Problems[i].Namespace < ov.Problems[j].Namespace
		}
		return ov.Problems[i].Name < ov.Problems[j].Name
	})
	if len(ov.Problems) > maxOverviewProblems {
		ov.Problems = ov.Problems[:maxOverviewProblems]
	}

	if len(errs) > 0 {
		ov.Errors = errs
	}
	return ov, nil
}

// --- wire structs for the resources the viewer reads -----------------------

type objectMeta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace"`
	CreationTimestamp string            `json:"creationTimestamp"`
	Labels            map[string]string `json:"labels"`
}

type k8sNamespace struct {
	Metadata objectMeta `json:"metadata"`
	Status   struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

type k8sNode struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Unschedulable bool `json:"unschedulable"`
	} `json:"spec"`
	Status struct {
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
		Capacity  map[string]string `json:"capacity"`
		Addresses []struct {
			Type    string `json:"type"`
			Address string `json:"address"`
		} `json:"addresses"`
		NodeInfo struct {
			KubeletVersion string `json:"kubeletVersion"`
		} `json:"nodeInfo"`
	} `json:"status"`
}

type containerStatus struct {
	Ready        bool `json:"ready"`
	RestartCount int  `json:"restartCount"`
	State        struct {
		Waiting *struct {
			Reason string `json:"reason"`
		} `json:"waiting"`
		Terminated *struct {
			Reason   string `json:"reason"`
			ExitCode int    `json:"exitCode"`
		} `json:"terminated"`
	} `json:"state"`
}

type k8sPod struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		NodeName   string `json:"nodeName"`
		Containers []struct {
			Name string `json:"name"`
		} `json:"containers"`
	} `json:"spec"`
	Status struct {
		Phase             string            `json:"phase"`
		Reason            string            `json:"reason"`
		PodIP             string            `json:"podIP"`
		ContainerStatuses []containerStatus `json:"containerStatuses"`
	} `json:"status"`
}

type k8sDeployment struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Replicas *int `json:"replicas"`
		Paused   bool `json:"paused"`
	} `json:"spec"`
	Status struct {
		Replicas            int `json:"replicas"`
		ReadyReplicas       int `json:"readyReplicas"`
		AvailableReplicas   int `json:"availableReplicas"`
		UpdatedReplicas     int `json:"updatedReplicas"`
		UnavailableReplicas int `json:"unavailableReplicas"`
	} `json:"status"`
}

type k8sStatefulSet struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Replicas *int `json:"replicas"`
	} `json:"spec"`
	Status struct {
		Replicas          int `json:"replicas"`
		ReadyReplicas     int `json:"readyReplicas"`
		CurrentReplicas   int `json:"currentReplicas"`
		AvailableReplicas int `json:"availableReplicas"`
		UpdatedReplicas   int `json:"updatedReplicas"`
	} `json:"status"`
}

type k8sDaemonSet struct {
	Metadata objectMeta `json:"metadata"`
	Status   struct {
		DesiredNumberScheduled int `json:"desiredNumberScheduled"`
		NumberReady            int `json:"numberReady"`
		NumberAvailable        int `json:"numberAvailable"`
		NumberMisscheduled     int `json:"numberMisscheduled"`
		UpdatedNumberScheduled int `json:"updatedNumberScheduled"`
	} `json:"status"`
}

type k8sJob struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Completions *int `json:"completions"`
	} `json:"spec"`
	Status struct {
		Active    int `json:"active"`
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	} `json:"status"`
}

type k8sCronJob struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Schedule string `json:"schedule"`
		Suspend  bool   `json:"suspend"`
	} `json:"spec"`
	Status struct {
		Active []struct {
			Name string `json:"name"`
		} `json:"active"`
		LastScheduleTime string `json:"lastScheduleTime"`
	} `json:"status"`
}

type k8sService struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Type         string `json:"type"`
		ClusterIP    string `json:"clusterIP"`
		ExternalName string `json:"externalName"`
		Ports        []struct {
			Port     int    `json:"port"`
			Protocol string `json:"protocol"`
		} `json:"ports"`
	} `json:"spec"`
	Status struct {
		LoadBalancer struct {
			Ingress []struct {
				IP       string `json:"ip"`
				Hostname string `json:"hostname"`
			} `json:"ingress"`
		} `json:"loadBalancer"`
	} `json:"status"`
}

type k8sIngress struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Rules []struct {
			Host string `json:"host"`
		} `json:"rules"`
		TLS []struct {
			Hosts []string `json:"hosts"`
		} `json:"tls"`
	} `json:"spec"`
	Status struct {
		LoadBalancer struct {
			Ingress []struct {
				IP       string `json:"ip"`
				Hostname string `json:"hostname"`
			} `json:"ingress"`
		} `json:"loadBalancer"`
	} `json:"status"`
}

type k8sEvent struct {
	Metadata       objectMeta `json:"metadata"`
	InvolvedObject struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"involvedObject"`
	Reason         string `json:"reason"`
	Message        string `json:"message"`
	Count          int    `json:"count"`
	Type           string `json:"type"`
	LastTimestamp  string `json:"lastTimestamp"`
	FirstTimestamp string `json:"firstTimestamp"`
	EventTime      string `json:"eventTime"`
	Series         *struct {
		Count            int    `json:"count"`
		LastObservedTime string `json:"lastObservedTime"`
	} `json:"series"`
}

func (e k8sEvent) lastSeen() string {
	for _, s := range []string{e.LastTimestamp, e.EventTime, e.Metadata.CreationTimestamp, e.FirstTimestamp} {
		if strings.TrimSpace(s) != "" && !strings.HasPrefix(s, "0001-") {
			return s
		}
	}
	if e.Series != nil && e.Series.LastObservedTime != "" {
		return e.Series.LastObservedTime
	}
	return e.Metadata.CreationTimestamp
}

func newerEvent(a, b string) bool {
	ta, eb := parseTime(a), parseTime(b)
	if !ta.IsZero() || !eb.IsZero() {
		if ta.IsZero() {
			return false
		}
		if eb.IsZero() {
			return true
		}
		return ta.After(eb)
	}
	return a > b
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// --- kubectl output helpers ------------------------------------------------

func parseList(raw []byte) ([]json.RawMessage, error) {
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 {
		return nil, nil
	}
	var probe struct {
		Items []json.RawMessage `json:"items"`
		Kind  string            `json:"kind"`
	}
	if err := json.Unmarshal(trim, &probe); err != nil {
		return nil, err
	}
	if probe.Items != nil {
		return probe.Items, nil
	}
	if probe.Kind != "" {
		return []json.RawMessage{trim}, nil
	}
	return nil, errors.New("unexpected kubectl output (no items)")
}

func itemKind(raw json.RawMessage) string {
	var probe struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(raw, &probe) != nil {
		return ""
	}
	return probe.Kind
}

// --- per-kind summaries ----------------------------------------------------

func (p k8sPod) phase() string {
	if strings.TrimSpace(p.Status.Phase) == "" {
		return "Unknown"
	}
	return p.Status.Phase
}

func (p k8sPod) readyCount() int {
	n := 0
	for _, cs := range p.Status.ContainerStatuses {
		if cs.Ready {
			n++
		}
	}
	return n
}

func (p k8sPod) containerCount() int {
	n := len(p.Status.ContainerStatuses)
	if c := len(p.Spec.Containers); c > n {
		n = c
	}
	return n
}

func (p k8sPod) restarts() int {
	total := 0
	for _, cs := range p.Status.ContainerStatuses {
		total += cs.RestartCount
	}
	return total
}

func (p k8sPod) waitingReason() string {
	for _, cs := range p.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
			return cs.State.Waiting.Reason
		}
	}
	for _, cs := range p.Status.ContainerStatuses {
		if cs.State.Terminated != nil && cs.State.Terminated.ExitCode != 0 && cs.State.Terminated.Reason != "" && cs.State.Terminated.Reason != "Completed" {
			return cs.State.Terminated.Reason
		}
	}
	return ""
}

func podIssue(p k8sPod) (PodIssue, bool) {
	phase := p.phase()
	waiting := p.waitingReason()
	bad := (phase != "Running" && phase != "Succeeded") || waiting != ""
	if !bad && phase == "Running" && p.containerCount() > 0 && p.readyCount() < p.containerCount() {
		bad = true
	}
	if !bad {
		return PodIssue{}, false
	}
	reason := waiting
	if reason == "" {
		reason = p.Status.Reason
	}
	if reason == "" {
		reason = phase
	}
	return PodIssue{
		Namespace: p.Metadata.Namespace,
		Name:      p.Metadata.Name,
		Phase:     phase,
		Reason:    reason,
		Restarts:  p.restarts(),
		Node:      p.Spec.NodeName,
	}, true
}

func issueRank(reason string) int {
	switch reason {
	case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "CreateContainerConfigError", "InvalidImageName", "OOMKilled":
		return 0
	case "Failed":
		return 1
	case "Pending", "Unknown", "ContainerCreating", "PodInitializing":
		return 2
	}
	return 3
}

func nodeReady(n k8sNode) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True"
		}
	}
	return false
}

func nodeRoles(meta objectMeta) []string {
	var roles []string
	if r := meta.Labels["kubernetes.io/role"]; r != "" {
		roles = append(roles, r)
	}
	for k, v := range meta.Labels {
		if strings.HasPrefix(k, "node-role.kubernetes.io/") {
			r := strings.TrimPrefix(k, "node-role.kubernetes.io/")
			if r != "" && v != "false" {
				roles = append(roles, r)
			}
		}
	}
	sort.Strings(roles)
	out := roles[:0]
	for _, r := range roles {
		if len(out) == 0 || out[len(out)-1] != r {
			out = append(out, r)
		}
	}
	return out
}

func nodeAddress(n k8sNode) string {
	var external string
	for _, a := range n.Status.Addresses {
		switch a.Type {
		case "InternalIP":
			if a.Address != "" {
				return a.Address
			}
		case "ExternalIP":
			if a.Address != "" {
				external = a.Address
			}
		}
	}
	return external
}

func nodeDetail(n k8sNode) NodeDetail {
	return NodeDetail{
		Name:          n.Metadata.Name,
		Ready:         nodeReady(n),
		Roles:         nodeRoles(n.Metadata),
		Version:       n.Status.NodeInfo.KubeletVersion,
		CPU:           n.Status.Capacity["cpu"],
		Memory:        n.Status.Capacity["memory"],
		IP:            nodeAddress(n),
		Unschedulable: n.Spec.Unschedulable,
		CreatedAt:     n.Metadata.CreationTimestamp,
	}
}

func intOr(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

func deploymentSummary(d k8sDeployment) WorkloadSummary {
	desired := intOr(d.Spec.Replicas, 1)
	ready := d.Status.ReadyReplicas
	status := "degraded"
	switch {
	case d.Spec.Paused:
		status = "paused"
	case desired == 0 && ready == 0:
		status = "scaled"
	case ready >= desired:
		status = "healthy"
	case ready > 0:
		status = "progressing"
	}
	return WorkloadSummary{
		Kind: "Deployment", Namespace: d.Metadata.Namespace, Name: d.Metadata.Name,
		Ready: ready, Desired: desired, Available: d.Status.AvailableReplicas,
		Status: status, CreatedAt: d.Metadata.CreationTimestamp,
	}
}

func statefulSetSummary(st k8sStatefulSet) WorkloadSummary {
	desired := intOr(st.Spec.Replicas, 1)
	ready := st.Status.ReadyReplicas
	status := "degraded"
	switch {
	case desired == 0 && ready == 0:
		status = "scaled"
	case ready >= desired:
		status = "healthy"
	case ready > 0:
		status = "progressing"
	}
	return WorkloadSummary{
		Kind: "StatefulSet", Namespace: st.Metadata.Namespace, Name: st.Metadata.Name,
		Ready: ready, Desired: desired, Available: st.Status.AvailableReplicas,
		Status: status, CreatedAt: st.Metadata.CreationTimestamp,
	}
}

func daemonSetSummary(ds k8sDaemonSet) WorkloadSummary {
	desired := ds.Status.DesiredNumberScheduled
	ready := ds.Status.NumberReady
	status := "degraded"
	switch {
	case desired == 0:
		status = "scaled"
	case ready >= desired:
		status = "healthy"
	case ready > 0:
		status = "progressing"
	}
	return WorkloadSummary{
		Kind: "DaemonSet", Namespace: ds.Metadata.Namespace, Name: ds.Metadata.Name,
		Ready: ready, Desired: desired, Available: ds.Status.NumberAvailable,
		Status: status, CreatedAt: ds.Metadata.CreationTimestamp,
	}
}

func jobSummary(j k8sJob) WorkloadSummary {
	desired := intOr(j.Spec.Completions, 1)
	status := "pending"
	switch {
	case j.Status.Succeeded >= desired:
		status = "complete"
	case j.Status.Failed > 0 && j.Status.Active == 0:
		status = "failed"
	case j.Status.Active > 0:
		status = "running"
	}
	return WorkloadSummary{
		Kind: "Job", Namespace: j.Metadata.Namespace, Name: j.Metadata.Name,
		Ready: j.Status.Succeeded, Desired: desired, Status: status,
		CreatedAt: j.Metadata.CreationTimestamp,
	}
}

func workloadLess(a, b WorkloadSummary) bool {
	ra, rb := workloadKindRank(a.Kind), workloadKindRank(b.Kind)
	if ra != rb {
		return ra < rb
	}
	if a.Namespace != b.Namespace {
		return a.Namespace < b.Namespace
	}
	return a.Name < b.Name
}

func workloadKindRank(kind string) int {
	switch kind {
	case "Deployment":
		return 0
	case "StatefulSet":
		return 1
	case "DaemonSet":
		return 2
	case "Job":
		return 3
	}
	return 9
}
