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
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/cache"

	"sigs.k8s.io/external-dns/source/annotations"
	"sigs.k8s.io/external-dns/source/informers"
)

var slimTestTime = metav1.NewTime(time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC))

// fullPod is a ReplicaSet-owned pod roughly as the API server returns it.
func fullPod(i int) *v1.Pod {
	probe := func(path string) *v1.Probe {
		return &v1.Probe{
			HTTPGet:       &v1.HTTPGetAction{Path: path, Port: intstr.FromInt32(8080), Scheme: v1.URISchemeHTTP},
			PeriodSeconds: 10, TimeoutSeconds: 1, SuccessThreshold: 1, FailureThreshold: 3,
		}
	}
	container := func(name, image string) v1.Container {
		return v1.Container{
			Name: name, Image: image, ImagePullPolicy: v1.PullIfNotPresent,
			Ports: []v1.ContainerPort{{Name: "http", ContainerPort: 8080, Protocol: v1.ProtocolTCP}},
			Env: []v1.EnvVar{
				{Name: "LOG_LEVEL", Value: "info"},
				{Name: "POD_NAME", ValueFrom: &v1.EnvVarSource{FieldRef: &v1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "metadata.name"}}},
				{Name: "DATABASE_URL", Value: "postgres://db.default.svc.cluster.local:5432/app"},
			},
			Resources: v1.ResourceRequirements{
				Requests: v1.ResourceList{v1.ResourceCPU: resource.MustParse("100m"), v1.ResourceMemory: resource.MustParse("128Mi")},
				Limits:   v1.ResourceList{v1.ResourceMemory: resource.MustParse("256Mi")},
			},
			LivenessProbe:            probe("/healthz"),
			ReadinessProbe:           probe("/ready"),
			VolumeMounts:             []v1.VolumeMount{{Name: "kube-api-access", MountPath: "/var/run/secrets/kubernetes.io/serviceaccount", ReadOnly: true}},
			TerminationMessagePath:   "/dev/termination-log",
			TerminationMessagePolicy: v1.TerminationMessageReadFile,
		}
	}
	status := func(name, image string) v1.ContainerStatus {
		return v1.ContainerStatus{
			Name: name, Image: image, Ready: true,
			ImageID:     image + "@sha256:4f53e2564790c8e7856ec08e384732aa38dc43c52f02952483e3f003afbf23db",
			ContainerID: "containerd://9a8c7e3b1f2d4c5e6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f4a5b6c7d8e9f",
			State:       v1.ContainerState{Running: &v1.ContainerStateRunning{StartedAt: slimTestTime}},
		}
	}
	ip := fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff)
	return &v1.Pod{
		Name:      fmt.Sprintf("web-7d9f8b6c5d-%05d", i),
		Namespace: "default",
		Labels:    map[string]string{"app": "web", "pod-template-hash": "7d9f8b6c5d"},
		Annotations: map[string]string{
			annotations.TargetKey:  "203.0.113.10",
			"prometheus.io/scrape": "true",
		},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "web-7d9f8b6c5d", UID: "6a7b8c9d-0e1f-4a2b-3c4d-5e6f7a8b9c0d"}},
		Spec: v1.PodSpec{
			Containers: []v1.Container{container("app", "registry.example.com/shop/web:v1.42.0"), container("sidecar", "registry.example.com/infra/proxy:v2.3.1")},
			Volumes: []v1.Volume{{Name: "kube-api-access", Projected: &v1.ProjectedVolumeSource{Sources: []v1.VolumeProjection{
				{ConfigMap: &v1.ConfigMapProjection{Name: "kube-root-ca.crt", Items: []v1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}}}},
			}}}},
			Hostname:           "web-0",
			NodeName:           fmt.Sprintf("node-%03d", i%50),
			ServiceAccountName: "default",
			Tolerations:        []v1.Toleration{{Key: "node.kubernetes.io/not-ready", Operator: v1.TolerationOpExists, Effect: v1.TaintEffectNoExecute}},
		},
		Status: v1.PodStatus{
			Phase:     v1.PodRunning,
			HostIP:    "192.168.1.10",
			HostIPs:   []v1.HostIP{{IP: "192.168.1.10"}},
			PodIP:     ip,
			PodIPs:    []v1.PodIP{{IP: ip}},
			StartTime: &slimTestTime,
			QOSClass:  v1.PodQOSBurstable,
			Conditions: []v1.PodCondition{
				{Type: v1.ContainersReady, Status: v1.ConditionTrue, LastTransitionTime: slimTestTime},
				{Type: v1.PodReady, Status: v1.ConditionTrue, LastTransitionTime: slimTestTime, Reason: "PodCompleted"},
			},
			ContainerStatuses: []v1.ContainerStatus{status("app", "registry.example.com/shop/web:v1.42.0"), status("sidecar", "registry.example.com/infra/proxy:v2.3.1")},
		},
	}
}

func fullNode() *v1.Node {
	return &v1.Node{
		Name:        "node-000",
		Labels:      map[string]string{v1.LabelNodeExcludeBalancers: "false", "kubernetes.io/os": "linux"},
		Annotations: map[string]string{"csi.volume.kubernetes.io/nodeid": `{"ebs.csi.aws.com":"i-0123456789abcdef0"}`},
		Spec: v1.NodeSpec{
			PodCIDR:       "10.244.0.0/24",
			ProviderID:    "aws:///eu-central-1a/i-0123456789abcdef0",
			Taints:        []v1.Taint{{Key: karpenterDisruptedTaint, Effect: v1.TaintEffectNoSchedule}},
			Unschedulable: true,
		},
		Status: v1.NodeStatus{
			Addresses:  []v1.NodeAddress{{Type: v1.NodeInternalIP, Address: "192.168.1.10"}, {Type: v1.NodeExternalIP, Address: "203.0.113.10"}},
			Capacity:   v1.ResourceList{v1.ResourceCPU: resource.MustParse("4")},
			Conditions: []v1.NodeCondition{{Type: v1.NodeReady, Status: v1.ConditionTrue}},
			Images:     []v1.ContainerImage{{Names: []string{"registry.example.com/shop/web:v1.42.0"}, SizeBytes: 123456789}},
			NodeInfo:   v1.NodeSystemInfo{KubeletVersion: "v1.37.0", OSImage: "Ubuntu 26.04 LTS"},
		},
	}
}

func TestSlimServicePod(t *testing.T) {
	pod := fullPod(1)
	pod.DeletionTimestamp = &slimTestTime
	slimServicePod(pod)

	want := fullPod(1)
	want.DeletionTimestamp = &slimTestTime
	want.OwnerReferences = nil
	want.Spec = v1.PodSpec{Hostname: "web-0", NodeName: "node-001"}
	want.Status = v1.PodStatus{
		Phase:      v1.PodRunning,
		HostIP:     "192.168.1.10",
		Conditions: []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionTrue}},
	}
	assert.Equal(t, want, pod)

	slimServicePod(pod)
	assert.Equal(t, want, pod, "mutator must be idempotent")
}

func TestSlimLookupNode(t *testing.T) {
	node := fullNode()
	slimLookupNode(node)

	want := fullNode()
	want.Annotations = nil
	want.Spec = v1.NodeSpec{Taints: want.Spec.Taints, Unschedulable: true}
	want.Status = v1.NodeStatus{Addresses: want.Status.Addresses}
	assert.Equal(t, want, node)

	slimLookupNode(node)
	assert.Equal(t, want, node, "mutator must be idempotent")
}

// BenchmarkServicePodCache measures the live heap a cached Pod costs in the
// service source, with the metadata-only transform it used before and with
// slimServicePod added.
//
//	go test -run '^$' -bench BenchmarkServicePodCache -benchtime 5x ./source/
func BenchmarkServicePodCache(b *testing.B) {
	const n = 10000
	metadataOnly := informers.TransformerWithOptions[*v1.Pod](
		informers.TransformRemoveManagedFields(),
		informers.TransformRemoveLastAppliedConfig(),
		informers.TransformKeepAnnotationPrefix(annotations.AnnotationKeyPrefix),
	)
	for name, transform := range map[string]cache.TransformFunc{
		"metadata-only": metadataOnly,
		"slim":          informers.ChainTransforms(metadataOnly, informers.MutatingTransformer(slimServicePod)),
	} {
		b.Run(name, func(b *testing.B) {
			var total int64
			for b.Loop() {
				base := liveHeap()
				pods := make([]any, n)
				for i := range pods {
					obj, err := transform(fullPod(i))
					require.NoError(b, err)
					pods[i] = obj
				}
				total += liveHeap() - base
				runtime.KeepAlive(pods)
			}
			b.ReportMetric(float64(total)/float64(b.N)/n, "B/pod")
		})
	}
}

func liveHeap() int64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.HeapAlloc)
}
