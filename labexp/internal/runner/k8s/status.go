package k8s

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Minimal Kubernetes batch/v1 Job and v1 Pod JSON shapes decoded from kubectl
// `-o json` responses without importing k8s.io/client-go.

type k8sJob struct {
	Metadata k8sMeta      `json:"metadata"`
	Status   k8sJobStatus `json:"status"`
}

type k8sMeta struct {
	Name              string `json:"name"`
	Namespace         string `json:"namespace"`
	CreationTimestamp string `json:"creationTimestamp"`
}

type k8sJobStatus struct {
	Active     int32             `json:"active"`
	Succeeded  int32             `json:"succeeded"`
	Failed     int32             `json:"failed"`
	Conditions []k8sJobCondition `json:"conditions"`
}

type k8sJobCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type k8sPodList struct {
	Items []k8sPod `json:"items"`
}

type k8sPod struct {
	Metadata k8sMeta      `json:"metadata"`
	Status   k8sPodStatus `json:"status"`
}

type k8sPodStatus struct {
	Phase                 string               `json:"phase"`
	Reason                string               `json:"reason"`
	Message               string               `json:"message"`
	Conditions            []k8sPodCondition    `json:"conditions"`
	InitContainerStatuses []k8sContainerStatus `json:"initContainerStatuses"`
	ContainerStatuses     []k8sContainerStatus `json:"containerStatuses"`
}

type k8sPodCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type k8sContainerStatus struct {
	Name      string            `json:"name"`
	State     k8sContainerState `json:"state"`
	LastState k8sContainerState `json:"lastState"`
}

type k8sContainerState struct {
	Waiting    *k8sContainerStateWaiting    `json:"waiting"`
	Terminated *k8sContainerStateTerminated `json:"terminated"`
}

type k8sContainerStateWaiting struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type k8sContainerStateTerminated struct {
	ExitCode int32  `json:"exitCode"`
	Signal   int32  `json:"signal"`
	Reason   string `json:"reason"`
	Message  string `json:"message"`
}

type jobOutcomeKind int

const (
	jobRunning jobOutcomeKind = iota
	jobComplete
	jobFailed
	jobDeadlineExceeded
)

type jobObservation struct {
	kind    jobOutcomeKind
	reason  string
	message string
}

type podObservation struct {
	podName           string
	phase             string
	exitCode          *int
	signal            string
	terminationReason string
	terminationMsg    string
	oomKilled         bool
	fastFailInfra     bool
	fastFailReason    string
	fastFailMessage   string
	evicted           bool
}

var fastFailWaitingReasons = []string{
	"ImagePullBackOff",
	"ErrImagePull",
	"InvalidImageName",
	"CreateContainerConfigError",
	"CreateContainerError",
	"RunContainerError",
}

var infraPodReasons = []string{
	"Evicted",
	"OutOfmemory",
	"OutOfcpu",
	"NodeAffinity",
	"NodeLost",
	"Preempting",
	"Shutdown",
}

func decodeJobJSON(raw []byte) (k8sJob, error) {
	var job k8sJob
	if err := json.Unmarshal(raw, &job); err != nil {
		return k8sJob{}, fmt.Errorf("decode job json: %w", err)
	}
	return job, nil
}

func decodePodListJSON(raw []byte) (k8sPodList, error) {
	var list k8sPodList
	if err := json.Unmarshal(raw, &list); err != nil {
		return k8sPodList{}, fmt.Errorf("decode pod list json: %w", err)
	}
	return list, nil
}

func inspectJobStatus(job k8sJob) jobObservation {
	for _, cond := range job.Status.Conditions {
		if cond.Status != "True" {
			continue
		}
		switch cond.Type {
		case "Complete":
			return jobObservation{
				kind:    jobComplete,
				reason:  cond.Reason,
				message: cond.Message,
			}
		case "Failed":
			if cond.Reason == "DeadlineExceeded" {
				return jobObservation{
					kind:    jobDeadlineExceeded,
					reason:  cond.Reason,
					message: cond.Message,
				}
			}
			return jobObservation{
				kind:    jobFailed,
				reason:  cond.Reason,
				message: cond.Message,
			}
		}
	}
	if job.Status.Succeeded > 0 {
		return jobObservation{kind: jobComplete, reason: "Succeeded"}
	}
	if job.Status.Failed > 0 {
		return jobObservation{kind: jobFailed, reason: "Failed"}
	}
	return jobObservation{kind: jobRunning}
}

func inspectPods(list k8sPodList) podObservation {
	if len(list.Items) == 0 {
		return podObservation{}
	}
	// Select the newest pod deterministically by CreationTimestamp, then Name.
	pod := list.Items[0]
	for _, candidate := range list.Items[1:] {
		if candidate.Metadata.CreationTimestamp > pod.Metadata.CreationTimestamp ||
			(candidate.Metadata.CreationTimestamp == pod.Metadata.CreationTimestamp &&
				candidate.Metadata.Name > pod.Metadata.Name) {
			pod = candidate
		}
	}

	obs := podObservation{
		podName: pod.Metadata.Name,
		phase:   pod.Status.Phase,
	}

	if pod.Status.Reason != "" {
		obs.terminationReason = pod.Status.Reason
		obs.terminationMsg = pod.Status.Message
		if pod.Status.Reason == "OOMKilled" {
			obs.oomKilled = true
		}
		if slices.Contains(infraPodReasons, pod.Status.Reason) {
			obs.evicted = true
		}
	}

	// Check init containers first for fast-fail image/config errors or OOM.
	for _, cs := range pod.Status.InitContainerStatuses {
		if cs.State.Waiting != nil && isFastFailWaitingReason(cs.State.Waiting.Reason) {
			obs.fastFailInfra = true
			obs.fastFailReason = cs.State.Waiting.Reason
			obs.fastFailMessage = cs.State.Waiting.Message
			obs.terminationReason = cs.State.Waiting.Reason
			obs.terminationMsg = cs.State.Waiting.Message
			return obs
		}
		if term := pickTerminated(cs); term != nil && term.Reason == "OOMKilled" {
			obs.oomKilled = true
			obs.terminationReason = "OOMKilled"
			obs.terminationMsg = term.Message
			code := int(term.ExitCode)
			obs.exitCode = &code
			return obs
		}
	}

	// Find primary experiment container status (prefer ContainerName, fallback to first).
	var target *k8sContainerStatus
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		if cs.Name == ContainerName {
			target = cs
			break
		}
	}
	if target == nil && len(pod.Status.ContainerStatuses) > 0 {
		target = &pod.Status.ContainerStatuses[0]
	}

	if target != nil {
		if target.State.Waiting != nil && isFastFailWaitingReason(target.State.Waiting.Reason) {
			obs.fastFailInfra = true
			obs.fastFailReason = target.State.Waiting.Reason
			obs.fastFailMessage = target.State.Waiting.Message
			obs.terminationReason = target.State.Waiting.Reason
			obs.terminationMsg = target.State.Waiting.Message
			return obs
		}
		if term := pickTerminated(*target); term != nil {
			code := int(term.ExitCode)
			obs.exitCode = &code
			if term.Signal > 0 {
				obs.signal = fmt.Sprintf("SIG%d", term.Signal)
			}
			if term.Reason != "" {
				obs.terminationReason = term.Reason
			}
			if term.Message != "" {
				obs.terminationMsg = term.Message
			}
			if term.Reason == "OOMKilled" {
				obs.oomKilled = true
			}
		}
	}

	return obs
}

func pickTerminated(cs k8sContainerStatus) *k8sContainerStateTerminated {
	if cs.State.Terminated != nil {
		return cs.State.Terminated
	}
	if cs.LastState.Terminated != nil {
		return cs.LastState.Terminated
	}
	return nil
}

func isFastFailWaitingReason(reason string) bool {
	return slices.Contains(fastFailWaitingReasons, strings.TrimSpace(reason))
}
