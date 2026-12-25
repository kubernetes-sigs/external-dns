/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package source

import (
	v1 "k8s.io/api/core/v1"
)

// Some sources keep private Pod and Node informers only to look objects up. These
// mutators drop what those lookups never read before the objects reach the cache
// (and, with WatchList, before the initial sync piles them up).
//
// They are safe only for informers whose objects never reach --fqdn-template,
// which may reference any field. A field read from such an informer must be kept
// here, or it reads as its zero value. Use them via informers.MutatingTransformer.

// slimServicePod keeps the Pod fields the service source reads: labels for the
// Service selector, annotations for targets, the deletion timestamp, and below.
func slimServicePod(pod *v1.Pod) {
	pod.OwnerReferences = nil
	pod.Spec = v1.PodSpec{
		Hostname: pod.Spec.Hostname,
		NodeName: pod.Spec.NodeName,
	}
	var ready []v1.PodCondition
	for _, c := range pod.Status.Conditions {
		if c.Type == v1.PodReady {
			// Only Type and Status feed isPodStatusReady; times and messages are dropped.
			ready = []v1.PodCondition{{Type: c.Type, Status: c.Status}}
			break
		}
	}
	pod.Status = v1.PodStatus{
		Phase:      pod.Status.Phase,
		Conditions: ready,
		HostIP:     pod.Status.HostIP,
	}
}

// slimLookupNode keeps the Node fields that NodePort targets and pod targets read:
// labels, the deletion timestamp, taints, the unschedulable flag and addresses.
// Node status carries the full image list, which dominates its size.
func slimLookupNode(node *v1.Node) {
	node.Annotations = nil
	node.Spec = v1.NodeSpec{
		Taints:        node.Spec.Taints,
		Unschedulable: node.Spec.Unschedulable,
	}
	node.Status = v1.NodeStatus{
		Addresses: node.Status.Addresses,
	}
}
