package clusters

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxListRows = 500

// ResourceRow is one row of a resource table.
type ResourceRow struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	Status    string `json:"status,omitempty"`
	Detail    string `json:"detail,omitempty"`
	// Tone is ok, warn, err, or empty for neutral.
	Tone      string `json:"tone,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
}

// ResourceList is the answer to reading one resource kind on a cluster.
type ResourceList struct {
	Cluster       string        `json:"cluster"`
	Resource      string        `json:"resource"`
	Namespace     string        `json:"namespace,omitempty"`
	AllNamespaces bool          `json:"allNamespaces"`
	Rows          []ResourceRow `json:"rows"`
	Total         int           `json:"total"`
	Truncated     bool          `json:"truncated,omitempty"`
}

// ObjectView is one resource's YAML (secrets with data redacted).
type ObjectView struct {
	Cluster   string `json:"cluster"`
	Resource  string `json:"resource"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	YAML      string `json:"yaml"`
}

// LogView is one pod's log tail.
type LogView struct {
	Logs      string `json:"logs"`
	Truncated bool   `json:"truncated,omitempty"`
}

var (
	resourceRe  = regexp.MustCompile(`^[a-z][a-z0-9.-]{0,62}$`)
	namespaceRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	objectRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,252}$`)
)

func normalizeResource(resource string) (string, error) {
	resource = strings.ToLower(strings.TrimSpace(resource))
	if resource == "" {
		return "", fmt.Errorf("resource is required (for example: pods, deployments, services, nodes)")
	}
	if !resourceRe.MatchString(resource) {
		return "", fmt.Errorf("invalid resource %q", resource)
	}
	return resource, nil
}

func validateNamespace(namespace string) error {
	namespace = strings.TrimSpace(namespace)
	if namespace == "" {
		return nil
	}
	if !namespaceRe.MatchString(namespace) {
		return fmt.Errorf("invalid namespace %q", namespace)
	}
	return nil
}

func validateObjectName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("name is required")
	}
	if !objectRe.MatchString(name) || strings.HasPrefix(name, "-") {
		return fmt.Errorf("invalid object name %q", name)
	}
	return nil
}

func isSecretResource(resource string) bool {
	return resource == "secret" || resource == "secrets"
}

func isPodResource(resource string) bool {
	switch resource {
	case "pod", "pods", "po":
		return true
	}
	return false
}

// Resources lists one resource kind, optionally scoped to a namespace. An
// empty namespace reads every namespace; kubectl accepts -A for cluster-scoped
// kinds too, so a caller does not need to know which kind is namespaced.
func (s *Service) Resources(ctx context.Context, clusterName, resource, namespace string, _ bool) (ResourceList, error) {
	resource, err := normalizeResource(resource)
	if err != nil {
		return ResourceList{}, err
	}
	if err := validateNamespace(namespace); err != nil {
		return ResourceList{}, err
	}
	c, err := s.findCluster(ctx, clusterName)
	if err != nil {
		return ResourceList{}, err
	}
	if err := ensureAccessible(c); err != nil {
		return ResourceList{}, err
	}
	args := []string{"get", resource}
	if namespace != "" {
		args = append(args, "-n", namespace)
	} else {
		args = append(args, "-A")
	}
	args = append(args, "-o", "json")
	res, err := s.kubectlOutput(ctx, c, queryTimeout, args...)
	if err != nil {
		return ResourceList{}, err
	}
	items, err := parseList(res.Stdout)
	if err != nil {
		return ResourceList{}, fmt.Errorf("parse %s: %w", resource, err)
	}
	rows := make([]ResourceRow, 0, len(items))
	for _, raw := range items {
		if isSecretResource(resource) {
			raw = redactSecret(raw)
		}
		if row, ok := rowFromItem(resource, raw); ok {
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Namespace != rows[j].Namespace {
			return rows[i].Namespace < rows[j].Namespace
		}
		return rows[i].Name < rows[j].Name
	})
	total := len(rows)
	truncated := false
	if len(rows) > maxListRows {
		rows = rows[:maxListRows]
		truncated = true
	}
	return ResourceList{
		Cluster: c.Name, Resource: resource, Namespace: namespace,
		AllNamespaces: namespace == "",
		Rows:          rows, Total: total, Truncated: truncated,
	}, nil
}

// ResourceYAML reads one object as YAML. Secrets have their data values
// replaced before leaving the daemon.
func (s *Service) ResourceYAML(ctx context.Context, clusterName, resource, objectName, namespace string) (ObjectView, error) {
	resource, err := normalizeResource(resource)
	if err != nil {
		return ObjectView{}, err
	}
	objectName = strings.TrimSpace(objectName)
	if err := validateObjectName(objectName); err != nil {
		return ObjectView{}, err
	}
	if err := validateNamespace(namespace); err != nil {
		return ObjectView{}, err
	}
	c, err := s.findCluster(ctx, clusterName)
	if err != nil {
		return ObjectView{}, err
	}
	if err := ensureAccessible(c); err != nil {
		return ObjectView{}, err
	}
	args := []string{"get", resource, objectName}
	if namespace != "" {
		args = append(args, "-n", namespace)
	}
	if isSecretResource(resource) {
		args = append(args, "-o", "json")
		res, err := s.kubectlOutput(ctx, c, queryTimeout, args...)
		if err != nil {
			return ObjectView{}, err
		}
		redacted := redactSecret(res.Stdout)
		var obj any
		if err := json.Unmarshal(redacted, &obj); err != nil {
			return ObjectView{}, fmt.Errorf("parse secret: %w", err)
		}
		out, err := yaml.Marshal(obj)
		if err != nil {
			return ObjectView{}, err
		}
		return ObjectView{
			Cluster: c.Name, Resource: resource, Name: objectName, Namespace: namespace, YAML: string(out),
		}, nil
	}
	args = append(args, "-o", "yaml")
	res, err := s.kubectlOutput(ctx, c, queryTimeout, args...)
	if err != nil {
		return ObjectView{}, err
	}
	return ObjectView{
		Cluster: c.Name, Resource: resource, Name: objectName, Namespace: namespace, YAML: string(res.Stdout),
	}, nil
}

// Describe runs kubectl describe for a tool caller.
func (s *Service) Describe(ctx context.Context, clusterName, resource, objectName, namespace string) (string, error) {
	resource, err := normalizeResource(resource)
	if err != nil {
		return "", err
	}
	objectName = strings.TrimSpace(objectName)
	if err := validateObjectName(objectName); err != nil {
		return "", err
	}
	if err := validateNamespace(namespace); err != nil {
		return "", err
	}
	c, err := s.findCluster(ctx, clusterName)
	if err != nil {
		return "", err
	}
	if err := ensureAccessible(c); err != nil {
		return "", err
	}
	args := []string{"describe", resource, objectName}
	if namespace != "" {
		args = append(args, "-n", namespace)
	}
	res, err := s.kubectlOutput(ctx, c, queryTimeout, args...)
	if err != nil {
		return "", err
	}
	return clip(string(res.Stdout), 256<<10), nil
}

// Logs reads a pod's logs, optionally for one container and bounded by tail.
func (s *Service) Logs(ctx context.Context, clusterName, pod, namespace, container string, tail int) (LogView, error) {
	pod = strings.TrimSpace(pod)
	if err := validateObjectName(pod); err != nil {
		return LogView{}, fmt.Errorf("pod: %w", err)
	}
	if err := validateNamespace(namespace); err != nil {
		return LogView{}, err
	}
	container = strings.TrimSpace(container)
	if container != "" && (!objectRe.MatchString(container) || strings.HasPrefix(container, "-")) {
		return LogView{}, fmt.Errorf("invalid container %q", container)
	}
	if tail <= 0 {
		tail = 200
	}
	if tail > 5000 {
		tail = 5000
	}
	c, err := s.findCluster(ctx, clusterName)
	if err != nil {
		return LogView{}, err
	}
	if err := ensureAccessible(c); err != nil {
		return LogView{}, err
	}
	args := []string{"logs", pod}
	if namespace != "" {
		args = append(args, "-n", namespace)
	}
	if container != "" {
		args = append(args, "-c", container)
	}
	args = append(args, fmt.Sprintf("--tail=%d", tail))
	res, err := s.kubectlOutput(ctx, c, logsTimeout, args...)
	if err != nil {
		return LogView{}, err
	}
	text := string(res.Stdout)
	truncated := res.Truncated
	if len(text) > maxLogBytes {
		text = clip(text, maxLogBytes)
		truncated = true
	}
	return LogView{Logs: text, Truncated: truncated}, nil
}

// podLogTail is a best-effort log digest for cluster context about a pod.
func (s *Service) podLogTail(ctx context.Context, c Cluster, pod, namespace string, tail int) (string, bool) {
	args := []string{"logs", pod}
	if namespace != "" {
		args = append(args, "-n", namespace)
	}
	args = append(args, "--all-containers=true", fmt.Sprintf("--tail=%d", tail))
	res, err := s.kubectlOutput(ctx, c, logsTimeout, args...)
	if err != nil {
		return "", false
	}
	text := strings.TrimRight(string(res.Stdout), "\n")
	if text == "" {
		return "", false
	}
	return clip(text, 8<<10), true
}

func redactSecret(raw []byte) []byte {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw
	}
	for _, key := range []string{"data", "stringData"} {
		if m, ok := obj[key].(map[string]any); ok {
			for k := range m {
				m[k] = "<redacted>"
			}
		}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

// --- row rendering ---------------------------------------------------------

type k8sSecret struct {
	Metadata   objectMeta     `json:"metadata"`
	Type       string         `json:"type"`
	Data       map[string]any `json:"data"`
	StringData map[string]any `json:"stringData"`
}

type k8sConfigMap struct {
	Metadata   objectMeta     `json:"metadata"`
	Data       map[string]any `json:"data"`
	BinaryData map[string]any `json:"binaryData"`
}

type k8sPVC struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		StorageClassName string   `json:"storageClassName"`
		AccessModes      []string `json:"accessModes"`
		Resources        struct {
			Requests map[string]string `json:"requests"`
		} `json:"resources"`
	} `json:"spec"`
	Status struct {
		Phase    string            `json:"phase"`
		Capacity map[string]string `json:"capacity"`
	} `json:"status"`
}

type k8sPV struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Capacity                      map[string]string `json:"capacity"`
		PersistentVolumeReclaimPolicy string            `json:"persistentVolumeReclaimPolicy"`
		StorageClassName              string            `json:"storageClassName"`
	} `json:"spec"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

func rowFromItem(resource string, raw []byte) (ResourceRow, bool) {
	var meta struct {
		Kind     string     `json:"kind"`
		Metadata objectMeta `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil || meta.Metadata.Name == "" {
		return ResourceRow{}, false
	}
	kind := meta.Kind
	if kind == "" {
		kind = displayResource(resource)
	}
	row := ResourceRow{
		Kind: kind, Name: meta.Metadata.Name, Namespace: meta.Metadata.Namespace,
		CreatedAt: meta.Metadata.CreationTimestamp,
	}
	switch kind {
	case "Pod":
		var p k8sPod
		if json.Unmarshal(raw, &p) != nil {
			return row, true
		}
		row.Status, row.Detail, row.Tone = podRow(p)
	case "Node":
		var n k8sNode
		if json.Unmarshal(raw, &n) != nil {
			return row, true
		}
		row.Status, row.Detail, row.Tone = nodeRow(n)
	case "Deployment":
		var d k8sDeployment
		if json.Unmarshal(raw, &d) != nil {
			return row, true
		}
		w := deploymentSummary(d)
		row.Status = fmt.Sprintf("%d/%d ready", w.Ready, w.Desired)
		row.Tone = workloadTone(w.Status)
		row.Detail = fmt.Sprintf("available %d · updated %d", d.Status.AvailableReplicas, d.Status.UpdatedReplicas)
		if d.Status.UnavailableReplicas > 0 {
			row.Detail += fmt.Sprintf(" · unavailable %d", d.Status.UnavailableReplicas)
		}
		if d.Spec.Paused {
			row.Detail += " · paused"
		}
	case "StatefulSet":
		var st k8sStatefulSet
		if json.Unmarshal(raw, &st) != nil {
			return row, true
		}
		w := statefulSetSummary(st)
		row.Status = fmt.Sprintf("%d/%d ready", w.Ready, w.Desired)
		row.Tone = workloadTone(w.Status)
		row.Detail = fmt.Sprintf("current %d · updated %d", st.Status.CurrentReplicas, st.Status.UpdatedReplicas)
	case "DaemonSet":
		var ds k8sDaemonSet
		if json.Unmarshal(raw, &ds) != nil {
			return row, true
		}
		w := daemonSetSummary(ds)
		row.Status = fmt.Sprintf("%d/%d ready", w.Ready, w.Desired)
		row.Tone = workloadTone(w.Status)
		row.Detail = fmt.Sprintf("available %d · updated %d · misscheduled %d",
			ds.Status.NumberAvailable, ds.Status.UpdatedNumberScheduled, ds.Status.NumberMisscheduled)
	case "Job":
		var j k8sJob
		if json.Unmarshal(raw, &j) != nil {
			return row, true
		}
		w := jobSummary(j)
		switch w.Status {
		case "complete":
			row.Status, row.Tone = "Complete", "ok"
		case "failed":
			row.Status, row.Tone = "Failed", "err"
		case "running":
			row.Status, row.Tone = "Running", "warn"
		default:
			row.Status, row.Tone = "Pending", "warn"
		}
		row.Detail = fmt.Sprintf("%d/%d succeeded · %d active · %d failed", j.Status.Succeeded, w.Desired, j.Status.Active, j.Status.Failed)
	case "CronJob":
		var cj k8sCronJob
		if json.Unmarshal(raw, &cj) != nil {
			return row, true
		}
		if cj.Spec.Suspend {
			row.Status, row.Tone = "Suspended", "warn"
		} else {
			row.Status, row.Tone = "Active", "ok"
		}
		parts := []string{}
		if cj.Spec.Schedule != "" {
			parts = append(parts, cj.Spec.Schedule)
		}
		if n := len(cj.Status.Active); n > 0 {
			parts = append(parts, fmt.Sprintf("%d active jobs", n))
		}
		if cj.Status.LastScheduleTime != "" {
			parts = append(parts, "last "+cj.Status.LastScheduleTime)
		}
		row.Detail = strings.Join(parts, " · ")
	case "Service":
		var svc k8sService
		if json.Unmarshal(raw, &svc) != nil {
			return row, true
		}
		row.Status = svc.Spec.Type
		if row.Status == "" {
			row.Status = "ClusterIP"
		}
		row.Tone = "ok"
		var parts []string
		if svc.Spec.ClusterIP != "" && svc.Spec.ClusterIP != "None" {
			parts = append(parts, svc.Spec.ClusterIP)
		}
		if svc.Spec.ExternalName != "" {
			parts = append(parts, svc.Spec.ExternalName)
		}
		if len(svc.Spec.Ports) > 0 {
			ports := make([]string, 0, len(svc.Spec.Ports))
			for i, p := range svc.Spec.Ports {
				if i >= 4 {
					ports = append(ports, "…")
					break
				}
				proto := p.Protocol
				if proto == "" {
					proto = "TCP"
				}
				ports = append(ports, fmt.Sprintf("%d/%s", p.Port, proto))
			}
			parts = append(parts, strings.Join(ports, ","))
		}
		for _, ing := range svc.Status.LoadBalancer.Ingress {
			switch {
			case ing.IP != "":
				parts = append(parts, "lb "+ing.IP)
			case ing.Hostname != "":
				parts = append(parts, "lb "+ing.Hostname)
			}
		}
		row.Detail = strings.Join(parts, " · ")
	case "Ingress":
		var ing k8sIngress
		if json.Unmarshal(raw, &ing) != nil {
			return row, true
		}
		row.Status = "Ingress"
		var hosts []string
		for _, r := range ing.Spec.Rules {
			if r.Host != "" {
				hosts = append(hosts, r.Host)
			}
		}
		var parts []string
		if len(hosts) > 0 {
			if len(hosts) > 3 {
				parts = append(parts, strings.Join(hosts[:3], ", ")+fmt.Sprintf(" +%d", len(hosts)-3))
			} else {
				parts = append(parts, strings.Join(hosts, ", "))
			}
		}
		if len(ing.Spec.TLS) > 0 {
			parts = append(parts, "TLS")
		}
		for _, lb := range ing.Status.LoadBalancer.Ingress {
			switch {
			case lb.IP != "":
				parts = append(parts, "lb "+lb.IP)
			case lb.Hostname != "":
				parts = append(parts, "lb "+lb.Hostname)
			}
		}
		row.Detail = strings.Join(parts, " · ")
	case "Event":
		var e k8sEvent
		if json.Unmarshal(raw, &e) != nil {
			return row, true
		}
		row.Status = e.Reason
		if e.Type == "Warning" {
			row.Tone = "warn"
		} else {
			row.Tone = "ok"
		}
		count := e.Count
		if count == 0 && e.Series != nil {
			count = e.Series.Count
		}
		target := strings.Trim(e.InvolvedObject.Kind+"/"+e.InvolvedObject.Name, "/")
		parts := []string{}
		if target != "" {
			parts = append(parts, target)
		}
		parts = append(parts, clip(e.Message, 160))
		if count > 1 {
			parts = append(parts, fmt.Sprintf("x%d", count))
		}
		if ls := e.lastSeen(); ls != "" {
			parts = append(parts, ls)
		}
		row.Detail = strings.Join(parts, " · ")
	case "Namespace":
		var ns k8sNamespace
		if json.Unmarshal(raw, &ns) != nil {
			return row, true
		}
		row.Status = ns.Status.Phase
		if row.Status == "" {
			row.Status = "Active"
		}
		row.Tone = "ok"
	case "Secret":
		var sec k8sSecret
		if json.Unmarshal(raw, &sec) != nil {
			return row, true
		}
		row.Status = sec.Type
		if row.Status == "" {
			row.Status = "Opaque"
		}
		row.Detail = fmt.Sprintf("%d keys (values redacted)", len(sec.Data)+len(sec.StringData))
	case "ConfigMap":
		var cm k8sConfigMap
		if json.Unmarshal(raw, &cm) != nil {
			return row, true
		}
		row.Status = "ConfigMap"
		row.Detail = fmt.Sprintf("%d keys", len(cm.Data)+len(cm.BinaryData))
	case "PersistentVolumeClaim":
		var pvc k8sPVC
		if json.Unmarshal(raw, &pvc) != nil {
			return row, true
		}
		row.Status = pvc.Status.Phase
		row.Tone = phaseTone(pvc.Status.Phase)
		cap := pvc.Status.Capacity["storage"]
		if cap == "" {
			cap = pvc.Spec.Resources.Requests["storage"]
		}
		parts := []string{}
		if cap != "" {
			parts = append(parts, cap)
		}
		if len(pvc.Spec.AccessModes) > 0 {
			parts = append(parts, shortModes(pvc.Spec.AccessModes))
		}
		if pvc.Spec.StorageClassName != "" {
			parts = append(parts, pvc.Spec.StorageClassName)
		}
		row.Detail = strings.Join(parts, " · ")
	case "PersistentVolume":
		var pv k8sPV
		if json.Unmarshal(raw, &pv) != nil {
			return row, true
		}
		row.Status = pv.Status.Phase
		row.Tone = phaseTone(pv.Status.Phase)
		parts := []string{}
		if cap := pv.Spec.Capacity["storage"]; cap != "" {
			parts = append(parts, cap)
		}
		if pv.Spec.PersistentVolumeReclaimPolicy != "" {
			parts = append(parts, pv.Spec.PersistentVolumeReclaimPolicy)
		}
		if pv.Spec.StorageClassName != "" {
			parts = append(parts, pv.Spec.StorageClassName)
		}
		row.Detail = strings.Join(parts, " · ")
	default:
		var probe struct {
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		}
		if json.Unmarshal(raw, &probe) == nil && probe.Status.Phase != "" {
			row.Status = probe.Status.Phase
			row.Tone = phaseTone(probe.Status.Phase)
		}
	}
	return row, true
}

func displayResource(resource string) string {
	if resource == "" {
		return ""
	}
	return strings.ToUpper(resource[:1]) + resource[1:]
}

func podRow(p k8sPod) (status, detail, tone string) {
	phase := p.phase()
	waiting := p.waitingReason()
	status = phase
	if phase != "Succeeded" && waiting != "" {
		status = waiting
	}
	ready, total := p.readyCount(), p.containerCount()
	switch {
	case phase == "Succeeded":
		tone = "ok"
	case phase == "Running" && waiting == "" && (total == 0 || ready >= total):
		tone = "ok"
	case status == "Pending" || status == "ContainerCreating" || status == "PodInitializing":
		tone = "warn"
	default:
		tone = "err"
	}
	var parts []string
	if total > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d ready", ready, total))
	}
	if r := p.restarts(); r > 0 {
		parts = append(parts, fmt.Sprintf("%d restarts", r))
	}
	if p.Spec.NodeName != "" {
		parts = append(parts, "node "+p.Spec.NodeName)
	}
	if p.Status.PodIP != "" {
		parts = append(parts, p.Status.PodIP)
	}
	detail = strings.Join(parts, " · ")
	return status, detail, tone
}

func nodeRow(n k8sNode) (status, detail, tone string) {
	nd := nodeDetail(n)
	if nd.Ready {
		status, tone = "Ready", "ok"
	} else {
		status, tone = "NotReady", "err"
	}
	if nd.Unschedulable {
		if nd.Ready {
			status = "Ready (cordoned)"
			tone = "warn"
		}
	}
	var parts []string
	if nd.CPU != "" {
		parts = append(parts, nd.CPU+" CPU")
	}
	if nd.Memory != "" {
		parts = append(parts, nd.Memory)
	}
	if nd.Version != "" {
		parts = append(parts, nd.Version)
	}
	if nd.IP != "" {
		parts = append(parts, nd.IP)
	}
	if len(nd.Roles) > 0 {
		parts = append(parts, strings.Join(nd.Roles, ","))
	}
	return status, strings.Join(parts, " · "), tone
}

func workloadTone(status string) string {
	switch status {
	case "healthy", "scaled":
		return "ok"
	case "complete":
		return "ok"
	case "progressing", "paused", "running", "pending":
		return "warn"
	case "degraded", "failed":
		return "err"
	}
	return ""
}

func phaseTone(phase string) string {
	switch strings.ToLower(phase) {
	case "bound", "active", "running", "succeeded", "available":
		return "ok"
	case "pending", "released", "terminating":
		return "warn"
	case "failed", "lost":
		return "err"
	}
	return ""
}

func shortModes(modes []string) string {
	out := make([]string, 0, len(modes))
	for _, m := range modes {
		switch m {
		case "ReadWriteOnce":
			out = append(out, "RWO")
		case "ReadOnlyMany":
			out = append(out, "ROX")
		case "ReadWriteMany":
			out = append(out, "RWX")
		case "ReadWriteOncePod":
			out = append(out, "RWOP")
		default:
			out = append(out, m)
		}
	}
	return strings.Join(out, ",")
}
