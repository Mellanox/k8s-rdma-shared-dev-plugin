[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](http://www.apache.org/licenses/LICENSE-2.0)
[![Go Report Card](https://goreportcard.com/badge/github.com/Mellanox/k8s-rdma-shared-dev-plugin)](https://goreportcard.com/report/github.com/Mellanox/rdma-cni)
[![Coverage Status](https://coveralls.io/repos/github/Mellanox/k8s-rdma-shared-dev-plugin/badge.svg)](https://coveralls.io/github/Mellanox/k8s-rdma-shared-dev-plugin)

# k8s-rdma-shared-dev-plugin

(https://hub.docker.com/r/mellanox/k8s-rdma-shared-dev-plugin)

This is simple rdma device plugin that support IB and RoCE HCA. This plugin runs as daemonset. Its container image is
available at mellanox/k8s-rdma-shared-dev-plugin.

# How to use device plugin

Run the commands below from the repository root.

**1.** Use CNI plugin such as Contiv, Calico, Cluster

Make sure to configure ib0 or appropriate IPoIB netdevice as the parent netdevice for creating overlay/virtual
netdevices.

**2.** Create ConfigMap and deploy Device Plugin

Deploy device plugin and create config map to describe mode as "hca" mode. This is per node configuration.

```
kubectl apply -k deployment/k8s/base
```

**3.** Create Test pod

Create test pod which requests 1 vhca resource.

```
kubectl create -f example/test-hca-pod.yaml
```

### Deploy the device plugin with CDI support
To use the device plugin with [CDI](https://github.com/cncf-tags/container-device-interface) support, do the following:
```
kubectl apply -k deployment/k8s/overlay
```
# How to use device plugin for RDMA

The device plugin can be used with macvlan for RoCE (RDMA over Ethernet). The two plugins provide different parts of
the pod configuration:

- The [macvlan CNI plugin](https://www.cni.dev/plugins/current/main/macvlan/) creates a network interface in the pod,
  backed by the host Ethernet interface specified by `master`. IPAM assigns the pod interface an IP address.
- The RDMA shared device plugin advertises a Kubernetes extended resource for selected host RDMA devices. When a
  container requests that resource, the plugin makes the associated RDMA character devices available to it
  (directly, or through CDI when enabled).

The macvlan interface itself is not an RDMA device or an RDMA extended resource. The RDMA capability comes from the
underlying RDMA-capable NIC and its driver. Requesting a shared resource does not create a VF or dedicate a NIC to
the pod; containers requesting the same resource share access to the selected RDMA devices.

This example requires a RoCE-capable Ethernet NIC, a loaded RDMA kernel stack, and an application image with the
RDMA userspace libraries and tools it needs. Use the same host interface for the macvlan `master` and the device
plugin's `ifNames` selector. Adapt interface names and IP addressing to your nodes and network.

**1.** use macvlan cni

The following is a node CNI configuration for a setup where macvlan provides the pod network. If your cluster uses
an existing primary CNI, configure macvlan as a secondary network through
[Multus](https://github.com/k8snetworkplumbingwg/multus-cni) and attach that network to the pod instead of replacing
the primary CNI configuration. A device-plugin resource request alone does not attach a network.
With `host-local` IPAM, allocate non-overlapping address ranges on different nodes.

```
# cat > /etc/cni/net.d/00-macvlan.conf <<EOF
{
    "cniVersion": "0.3.1",
    "name": "mynet",
    "type": "macvlan",
     "master": "enp0s0f0",
        "ipam": {
                "type": "host-local",
                "subnet": "10.56.217.0/24",
                "rangeStart": "10.56.217.171",
                "rangeEnd": "10.56.217.181",
                "routes": [
                        { "dst": "0.0.0.0/0" }
                ],
                "gateway": "10.56.217.1"
        }
}

EOF
```

**2.** Follow the steps in the previous section to deploy the device plugin

Before deploying, replace `data.config.json` in [the device-plugin ConfigMap](deployment/k8s/base/configmap.yaml)
with a configuration selecting the host interface used above:

```json
{
  "configList": [{
    "resourceName": "hca_shared_devices_a",
    "resourcePrefix": "rdma",
    "rdmaHcaMax": 1000,
    "selectors": {
      "ifNames": ["enp0s0f0"]
    }
  }]
}
```

This advertises `rdma/hca_shared_devices_a`. `rdmaHcaMax` sets the number of shared resource units advertised to
Kubernetes; it does not create 1000 physical NICs or macvlan interfaces.

**3.** Deploy RDMA pod application

The application container must request the resource advertised in step 2. For example, include this in its
container specification:

```yaml
resources:
  limits:
    rdma/hca_shared_devices_a: 1
```

See [the test pod](example/test-hca-pod.yaml) for a complete pod manifest. Adapt its image and command for your
application, and attach the macvlan network if using Multus. Use the matching resource name if you changed the
prefix or name in the device-plugin configuration.

```
kubectl create -f <rdma-app.yaml>
```

Verify that the node advertises the resource and that the container has both its macvlan interface/IP address and
the RDMA devices under `/dev/infiniband`. Device visibility alone does not verify RDMA connectivity: run an RDMA
test between pods using their macvlan IP addresses and confirm that your NIC, driver, and network support the
intended RoCE configuration.

# RDMA Shared Device Plugin Configurations

The plugin has several configuration fields, this section explains each field usage

```json
{
  "periodicUpdateInterval": 300,
  "configList": [{
      "resourceName": "hca_shared_devices_a",
      "resourcePrefix": "example_prefix",
      "rdmaHcaMax": 1000,
      "devices": ["ib0", "ib1"]
    },
    {
      "resourceName": "hca_shared_devices_b",
      "rdmaHcaMax": 500,
      "rdmaDeviceAllowlist": ["rdma_cm", "uverbs[0-9]+"],
      "selectors": {
        "vendors": ["15b3"],
        "deviceIDs": ["1017"],
        "ifNames": ["ib3", "ib4"]
      }
    }
  ]
}
```

`periodicUpdateInterval` is the time interval in seconds to update the resources according to host devices in case of
changes. Notes:

- if `periodicUpdateInterval` is 0 then periodic update for host devices will be disabled.
- if `periodicUpdateInterval` is not set then default periodic update interval of 60 seconds will be used.

`"configList"` should contain a list of config objects. Each config object may consist of following fields:

| Field            | Required | Description                                                                                                                       |     Type         | Default value | Example                                                 |
|------------------|----------|-----------------------------------------------------------------------------------------------------------------------------------|------------------|---------------|---------------------------------------------------------|
| "resourceName"   | Y        | Endpoint resource name. Should not contain special characters, must be unique in the scope of the resource prefix                 | string           | -             | "hca_shared_devices_a"                                  |
| "resourcePrefix" | N        | Endpoint resource prefix. Should not contain special characters                                                                   | string           | "rdma"        | "example_prefix"                                        |
| "rdmaHcaMax"     | Y        | Maximum number of RDMA resources that can be provided by the device plugin resource                                               | Integer          | -             | 1000                                                    |
| "rdmaDeviceAllowlist" | N   | RE2 patterns matched against complete RDMA character-device basenames at allocation                                               | `string` list    | all devices   | ["rdma_cm", "uverbs[0-9]+"]                             |
| "selectors"      | N        | A map of device selectors for filtering the devices. refer to [Device Selectors](#devices-selectors) section for more information | json object      | -             | selectors": {"vendors": ["15b3"],"deviceIDs": ["1017"]} |
| "devices"        | N        | A list of devices names to be selected, same as "ifNames" selector                                                                | `string` list    | -             | ["ib0", "ib1"]                                          |

Note: Either `selectors` or `devices` must be specified for a given resource, "selectors" is recommended.

Different resource prefixes may use the same resource name, for example `a.example/hca` and
`b.example/hca`. Omitting `resourcePrefix` is equivalent to setting it to `rdma` for uniqueness checks.
The advertised resource names and virtual device IDs are unchanged. CDI annotation keys identify
pools by their full resource name. Unique resource names keep their existing CDI spec filenames and
CDI device names. They also keep their existing socket endpoints when the paths fit the Unix socket
limit. Pools with a shared resource name use separate CDI spec filenames, device names, and bounded
socket identifiers. CDI specs keep aliases for saved allocations when their devices are still present.

With CDI enabled, stop the outgoing plugin on each node before starting its replacement if a
configuration change can move a CDI device name to another spec file. This includes switching
between unique and shared resource names, reordering pools that select the same device, and adding,
removing, or changing selectors for pools in a way that reassigns a compatibility alias. Overlapping
writers can define the same name in two specs, making saved allocations unresolvable. The default
DaemonSet rollout uses stop-before-start.


`rdmaDeviceAllowlist` limits only the character devices mounted into allocated containers. Device discovery and
verification still inspect the complete mapped device set. Each pattern is implicitly anchored to the complete basename;
for example, `uverbs[0-9]+` matches `uverbs0` but not `uverbs` or `uverbs0-extra`. Omitting the field preserves the
legacy behavior of allocating every mapped RDMA character device; setting it to an empty list allocates none.

## Devices Selectors

The following selectors are used for filtering the desired devices.

|    Field    |                          Description                           |     Type      |         Example          |
|-------------|----------------------------------------------------------------|---------------|--------------------------|
| "vendors"   | Target device's vendor Hex code as string                      | `string` list | "vendors": ["15b3"]      |
| "deviceIDs" | Target device's device Hex code as string                      | `string` list | "deviceIDs": ["1017"]    |
| "drivers"   | Target device driver names as string                           | `string` list | "drivers": ["mlx5_core"] |
| "ifNames"   | Target device name                                             | `string` list | "ifNames": ["enp2s2f0"]  |
| "linkTypes" | The link type of the net device associated with the PCI device | `string` list | "linkTypes": ["ether"]   |

[//]: # (The tables above generated using: https://ozh.github.io/ascii-tables/)

## Selectors Matching Process

The device plugin filters the host devices based on the provided selectors, if there are any missing selectors, the
device plugin ignores them. Device plugin performs logical OR between elements of a specific selector and logical AND is
performed between selectors.

# RDMA shared device plugin deployment with node labels

RDMA shared device plugin should be deployed on nodes that:

1. Have RDMA capable hardware
2. RDMA kernel stack is loaded

To allow proper node selection [Node Feature Discovery (NFD)](https://github.com/kubernetes-sigs/node-feature-discovery)
can be used to discover the node capabilities, and expose them as node labels.

1. If NFD is not already installed, deploy an NFD release compatible with your cluster. For example:

```sh
NFD_VERSION=v0.20.1
kubectl apply -k "https://github.com/kubernetes-sigs/node-feature-discovery/deployment/overlays/default?ref=${NFD_VERSION}"
```

2. After NFD has labeled the nodes, check which nodes have an NVIDIA/Mellanox RDMA adapter and the required modules loaded:

```sh
kubectl get nodes -l 'feature.node.kubernetes.io/rdma.capable=true,feature.node.kubernetes.io/rdma.available=true'
```

NFD's [built-in RDMA labels](https://github.com/kubernetes-sigs/node-feature-discovery/blob/v0.20.1/docs/usage/features.md#custom)
report hardware and loaded modules separately. `rdma.capable` matches PCI vendor `15b3`, and `rdma.available` checks
for `ib_uverbs` and `rdma_ucm`. For other RDMA hardware, use a label that identifies that hardware in place of
`rdma.capable`. If you already run NFD, check the labels emitted by your installed release.

To run the plugin only on the matching nodes, add the corresponding `nodeSelector` under `spec.template.spec` in
[the DaemonSet](deployment/k8s/base/daemonset.yaml):

```yaml
nodeSelector:
  feature.node.kubernetes.io/rdma.capable: "true"
  feature.node.kubernetes.io/rdma.available: "true"
```

# Docker image

RDMA shared device plugin uses `alpine` base image by default. To build RDMA shared device plugin with another base
image you need to pass `BASE_IMAGE` argument:

```
docker build -t k8s-rdma-shared-dev-plugin \
--build-arg BASE_IMAGE=registry.access.redhat.com/ubi8/ubi-minimal:latest \
.
```

> __Note:__ Building image with alpine v3.14.x requires Docker 20.10.0 or newer. for more information refer to
[Alpine 3.14.0 Release Notes](https://wiki.alpinelinux.org/wiki/Release_Notes_for_Alpine_3.14.0#faccessat2)

