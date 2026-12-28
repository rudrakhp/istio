// Copyright Istio Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package xds_test

import (
	"context"
	"testing"
	"time"

	cluster "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	tls "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	discovery "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	v1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"istio.io/api/label"
	networking "istio.io/api/networking/v1alpha3"
	"istio.io/istio/pilot/pkg/model"
	v3 "istio.io/istio/pilot/pkg/xds/v3"
	"istio.io/istio/pilot/test/xds"
	"istio.io/istio/pilot/test/xdstest"
	"istio.io/istio/pkg/config"
	"istio.io/istio/pkg/config/schema/gvk"
	"istio.io/istio/pkg/ptr"
	"istio.io/istio/pkg/slices"
	"istio.io/istio/pkg/test/util/assert"
	"istio.io/istio/pkg/util/sets"
)

func TestCDS(t *testing.T) {
	s := xds.NewFakeDiscoveryServer(t, xds.FakeOptions{})
	ads := s.ConnectADS().WithType(v3.ClusterType)
	ads.RequestResponseAck(t, nil)
}

func TestSAN(t *testing.T) {
	labels := map[string]string{"app": "test"}
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod",
			Namespace: "default",
			Labels:    labels,
		},
		Spec: v1.PodSpec{ServiceAccountName: "pod"},
		Status: v1.PodStatus{
			PodIP: "1.2.3.4",
			Phase: v1.PodPending,
		},
	}
	service := &v1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "example",
			Namespace: "default",
		},
		Spec: v1.ServiceSpec{
			Ports: []v1.ServicePort{{
				Name: "http",
				Port: 80,
			}},
			Selector:  labels,
			ClusterIP: "9.9.9.9",
		},
	}
	endpoint := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:      service.Name,
			Namespace: service.Namespace,
			Labels: map[string]string{
				discoveryv1.LabelServiceName: service.Name,
			},
		},
		Endpoints: []discoveryv1.Endpoint{{
			Addresses: []string{pod.Status.PodIP},
			TargetRef: &v1.ObjectReference{
				Kind:      "Pod",
				Namespace: pod.Namespace,
				Name:      pod.Name,
			},
		}},
		Ports: []discoveryv1.EndpointPort{{Name: ptr.Of("http"), Port: ptr.Of(int32(80))}},
	}
	dr := config.Config{
		Meta: config.Meta{
			GroupVersionKind: gvk.DestinationRule,
			Name:             "dr",
			Namespace:        "test",
		},
		Spec: &networking.DestinationRule{
			Host: "example.default.svc.cluster.local",
			TrafficPolicy: &networking.TrafficPolicy{Tls: &networking.ClientTLSSettings{
				Mode:              networking.ClientTLSSettings_MUTUAL,
				ClientCertificate: "fake",
				PrivateKey:        "fake",
				CaCertificates:    "fake",
			}},
		},
	}
	drIstioMTLS := config.Config{
		Meta: config.Meta{
			GroupVersionKind: gvk.DestinationRule,
			Name:             "dr",
			Namespace:        "test",
		},
		Spec: &networking.DestinationRule{
			Host: "example.default.svc.cluster.local",
			TrafficPolicy: &networking.TrafficPolicy{Tls: &networking.ClientTLSSettings{
				Mode:              networking.ClientTLSSettings_ISTIO_MUTUAL,
				ClientCertificate: "fake",
				PrivateKey:        "fake",
				CaCertificates:    "fake",
			}},
		},
	}
	// ServiceEntry for a Service in `default`, but with ServiceEntry in `test`. Proxy lives in `test`.
	seEDS := config.Config{
		Meta: config.Meta{
			Name:             "service-entry",
			Namespace:        "test",
			GroupVersionKind: gvk.ServiceEntry,
			Domain:           "cluster.local",
		},
		Spec: &networking.ServiceEntry{
			Hosts: []string{"example.default.svc.cluster.local"},
			Ports: []*networking.ServicePort{{
				Number:   80,
				Protocol: "HTTP",
				Name:     "http",
			}},
			SubjectAltNames: []string{"se-top"},
			Resolution:      networking.ServiceEntry_STATIC,
			Endpoints: []*networking.WorkloadEntry{{
				Address:        "1.1.1.1",
				ServiceAccount: "se-endpoint",
			}},
		},
	}
	// ServiceEntry for a Service in `default`, but with ServiceEntry in `test`. Proxy lives in `test`.
	seNONE := config.Config{
		Meta: config.Meta{
			Name:             "service-entry",
			Namespace:        "test",
			GroupVersionKind: gvk.ServiceEntry,
			Domain:           "cluster.local",
		},
		Spec: &networking.ServiceEntry{
			Hosts: []string{"example.default.svc.cluster.local"},
			Ports: []*networking.ServicePort{{
				Number:   80,
				Protocol: "HTTP",
				Name:     "http",
			}},
			SubjectAltNames: []string{"se-top"},
			Resolution:      networking.ServiceEntry_NONE,
		},
	}
	cases := []struct {
		name    string
		objs    []runtime.Object
		configs []config.Config
		sans    []string
	}{
		{
			name:    "Kubernetes service and EDS ServiceEntry",
			objs:    []runtime.Object{service, pod, endpoint},
			configs: []config.Config{dr, seEDS},
			// The ServiceEntry rule will "win" the conflict since it is in the proxy namespace.
			sans: []string{"se-top", "spiffe://cluster.local/ns/test/sa/se-endpoint"},
		},
		{
			name:    "Kubernetes service and NONE ServiceEntry",
			objs:    []runtime.Object{service, pod, endpoint},
			configs: []config.Config{dr, seNONE},
			// The ServiceEntry rule will "win" the conflict since it is in the proxy namespace.
			sans: []string{"se-top"},
		},
		{
			name:    "Kubernetes service and EDS ServiceEntry ISTIO_MUTUAL",
			objs:    []runtime.Object{service, pod, endpoint},
			configs: []config.Config{drIstioMTLS, seEDS},
			// The ServiceEntry rule will "win" the conflict since it is in the proxy namespace.
			sans: []string{"se-top", "spiffe://cluster.local/ns/test/sa/se-endpoint"},
		},
		{
			name:    "Kubernetes service and NONE ServiceEntry ISTIO_MUTUAL",
			objs:    []runtime.Object{service, pod, endpoint},
			configs: []config.Config{drIstioMTLS, seNONE},
			// The ServiceEntry rule will "win" the conflict since it is in the proxy namespace.
			sans: []string{"se-top"},
		},
		{
			name:    "NONE ServiceEntry ISTIO_MUTUAL",
			configs: []config.Config{drIstioMTLS, seNONE},
			// Totally broken; service level ServiceAccount are ignored.
			sans: []string{"se-top"},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			s := xds.NewFakeDiscoveryServer(t, xds.FakeOptions{
				Configs:           tt.configs,
				KubernetesObjects: tt.objs,
			})

			assertSANs := func(t *testing.T, clusters []*cluster.Cluster, c string, sans []string) {
				t.Helper()
				cluster := xdstest.ExtractClusters(clusters)[c]
				if cluster == nil {
					t.Fatal("cluster not found")
				}
				cluster.GetTransportSocket().GetTypedConfig()
				tl := xdstest.UnmarshalAny[tls.UpstreamTlsContext](t, cluster.GetTransportSocket().GetTypedConfig())
				vc := tl.GetCommonTlsContext().GetCombinedValidationContext().GetDefaultValidationContext()
				assert.Equal(t, xdstest.ExtractSubjectAltNames(vc, sans...), sets.SortedList(sets.New(sans...)))
			}
			// Run multiple assertions to verify idempotency; previous versions had issues here.
			for i := 0; i < 2; i++ {
				clusters := s.Clusters(s.SetupProxy(&model.Proxy{ConfigNamespace: "test"}))
				assertSANs(t, clusters, "outbound|80||example.default.svc.cluster.local", tt.sans)
				t.Logf("iteration %d passed", i)
			}
		})
	}
}

// When a headless service moves to a pod with a different service account, clients must receive the
// new SAN. Otherwise they reject the new pod's certificate.
func TestHeadlessServiceAccountChange(t *testing.T) {
	const (
		clusterName = "outbound|70||headless.default.svc.cluster.local"
		oldSAN      = "spiffe://cluster.local/ns/default/sa/old"
		newSAN      = "spiffe://cluster.local/ns/default/sa/new"
	)
	makePod := func(serviceAccount, ip string) *v1.Pod {
		return &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      serviceAccount,
				Namespace: "default",
				Labels:    map[string]string{"app": "headless", label.SecurityTlsMode.Name: model.IstioMutualTLSModeLabel},
			},
			Spec:   v1.PodSpec{ServiceAccountName: serviceAccount},
			Status: v1.PodStatus{PodIP: ip, Phase: v1.PodRunning},
		}
	}
	makeEndpoints := func(pod *v1.Pod) *discoveryv1.EndpointSlice {
		return &discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "headless",
				Namespace: "default",
				Labels:    map[string]string{discoveryv1.LabelServiceName: "headless"},
			},
			Endpoints: []discoveryv1.Endpoint{{
				Addresses: []string{pod.Status.PodIP},
				TargetRef: &v1.ObjectReference{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name},
			}},
			Ports: []discoveryv1.EndpointPort{{Name: ptr.Of("tcp"), Port: ptr.Of(int32(70))}},
		}
	}
	service := &v1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "headless", Namespace: "default"},
		Spec: v1.ServiceSpec{
			ClusterIP: v1.ClusterIPNone,
			Selector:  map[string]string{"app": "headless"},
			Ports:     []v1.ServicePort{{Name: "tcp", Port: 70}},
		},
	}
	oldPod, newPod := makePod("old", "10.0.0.1"), makePod("new", "10.0.0.2")

	s := xds.NewFakeDiscoveryServer(t, xds.FakeOptions{
		KubernetesObjects: []runtime.Object{service, oldPod, newPod, makeEndpoints(oldPod)},
		// One endpoint change triggers several events; merge them into one push, as in production.
		DebounceTime: 100 * time.Millisecond,
	})
	assertSAN := func(resp *discovery.DiscoveryResponse, want string) {
		t.Helper()
		var clusters []*cluster.Cluster
		for _, r := range resp.Resources {
			clusters = append(clusters, xdstest.UnmarshalAny[cluster.Cluster](t, r))
		}
		c := xdstest.ExtractClusters(clusters)[clusterName]
		if len(c.GetTransportSocketMatches()) == 0 {
			t.Fatalf("no mTLS settings found for cluster %s", clusterName)
		}
		tl := xdstest.UnmarshalAny[tls.UpstreamTlsContext](t, c.GetTransportSocketMatches()[0].GetTransportSocket().GetTypedConfig())
		vc := tl.GetCommonTlsContext().GetCombinedValidationContext().GetDefaultValidationContext()
		assert.Equal(t, xdstest.ExtractSubjectAltNames(vc, oldSAN, newSAN), []string{want})
	}

	// The gateway starts out trusting the old pod's identity.
	gateway := s.ConnectADS().
		WithType(v3.ClusterType).
		WithID("router~10.0.0.3~gateway.default~default.svc.cluster.local").
		WithTimeout(5 * time.Second)
	assertSAN(gateway.RequestResponseAck(t, nil), oldSAN)

	// Move the service to the new pod.
	_, err := s.KubeClient().Kube().DiscoveryV1().EndpointSlices("default").
		Update(context.Background(), makeEndpoints(newPod), metav1.UpdateOptions{})
	assert.NoError(t, err)

	// The gateway is told to trust the new pod's identity.
	assertSAN(gateway.ExpectResponse(t), newSAN)
}

func TestServiceEntryMerge(t *testing.T) {
	// Regression test for https://github.com/istio/istio/issues/50478
	s := xds.NewFakeDiscoveryServer(t, xds.FakeOptions{ConfigString: `apiVersion: networking.istio.io/v1
kind: ServiceEntry
metadata:
  name: se1
spec:
  hosts:
  - example.com
  ports:
  - name: port1
    number: 80
    protocol: HTTP
  resolution: DNS
---
apiVersion: networking.istio.io/v1
kind: ServiceEntry
metadata:
  name: se2
spec:
  hosts:
  - example.com
  ports:
  - name: port1
    number: 8080
    protocol: HTTP
  resolution: DNS
---
apiVersion: networking.istio.io/v1
kind: ServiceEntry
metadata:
  name: se3
spec:
  hosts:
  - example.com
  ports:
  - name: port1
    number: 80
    protocol: HTTP
  resolution: DNS
---
apiVersion: networking.istio.io/v1
kind: ServiceEntry
metadata:
  name: se4
spec:
  hosts:
  - example.com
  ports:
  - name: port1
    number: 80
    targetPort: 1234
    protocol: HTTP
  resolution: DNS
---
apiVersion: networking.istio.io/v1
kind: ServiceEntry
metadata:
  name: se5
spec:
  hosts:
  - example.com
  ports:
  - name: port1
    number: 80
    targetPort: 999
    protocol: HTTP
  resolution: DNS
  endpoints:
  - address: endpoint.example.com
  - address: endpoint-port-override.example.com
    ports:
      port1: 2345
`})

	res := xdstest.ExtractClusterEndpoints(s.Clusters(s.SetupProxy(nil)))
	// TODO(https://github.com/istio/istio/issues/50749) order should be deterministic
	slices.Sort(res["outbound|80||example.com"])
	assert.Equal(t, res, map[string][]string{
		"outbound|8080||example.com": {"example.com:8080"},
		// Kind of weird to have multiple here, but it is what it is...
		// If we had targetPort, etc, set here this would be required
		"outbound|80||example.com": {
			"endpoint-port-override.example.com:2345",
			"endpoint.example.com:999",
			"example.com:1234",
			"example.com:80",
			"example.com:80",
		},
	})
}

func TestGatewayCDSPushOnGatewayUpdate(t *testing.T) {
	gw1 := config.Config{
		Meta: config.Meta{
			GroupVersionKind: gvk.Gateway,
			Name:             "gw1",
			Namespace:        "default",
		},
		Spec: &networking.Gateway{
			Selector: map[string]string{"app": "ingressgateway"},
			Servers: []*networking.Server{{
				Port:  &networking.Port{Number: 80, Name: "http", Protocol: "HTTP"},
				Hosts: []string{"a.example.com"},
			}},
		},
	}

	s := xds.NewFakeDiscoveryServer(t, xds.FakeOptions{
		Configs: []config.Config{gw1},
	})
	ads := s.ConnectADS().
		WithType(v3.ClusterType).
		WithID("router~1.1.1.1~ingressgateway.default~default.svc.cluster.local").
		WithMetadata(model.NodeMetadata{
			Labels: map[string]string{"app": "ingressgateway"},
		})
	ads.RequestResponseAck(t, nil)

	// Editing only the existing Gateway's hosts does not affect clusters, so CDS is skipped.
	gw1Updated := gw1.DeepCopy()
	gw1Updated.Spec.(*networking.Gateway).Servers[0].Hosts = []string{"a.example.com", "b.example.com"}
	if _, err := s.Store().Update(gw1Updated); err != nil {
		t.Fatal(err)
	}
	ads.ExpectNoResponse(t)

	// Adding a second Gateway selecting the same proxy changes GatewayNames and triggers CDS.
	gw2 := config.Config{
		Meta: config.Meta{
			GroupVersionKind: gvk.Gateway,
			Name:             "gw2",
			Namespace:        "default",
		},
		Spec: &networking.Gateway{
			Selector: map[string]string{"app": "ingressgateway"},
			Servers: []*networking.Server{{
				Port:  &networking.Port{Number: 8080, Name: "http-2", Protocol: "HTTP"},
				Hosts: []string{"c.example.com"},
			}},
		},
	}
	if _, err := s.Store().Create(gw2); err != nil {
		t.Fatal(err)
	}
	ads.ExpectResponse(t)
}
