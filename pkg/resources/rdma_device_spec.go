// Copyright 2025 NVIDIA CORPORATION & AFFILIATES
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// SPDX-License-Identifier: Apache-2.0

package resources

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"

	"github.com/Mellanox/k8s-rdma-shared-dev-plugin/pkg/types"
	"github.com/Mellanox/k8s-rdma-shared-dev-plugin/pkg/utils"
)

type rdmaDeviceSpec struct {
	rdmaDevs []string
}

type allocationPciNetDevice struct {
	types.PciNetDevice
	rdmaSpec []*pluginapi.DeviceSpec
}

// Required RDMA devices
var requiredRdmaDevices = []string{"rdma_cm", "umad", "uverbs"}

func NewRdmaDeviceSpec(rdmaDevs []string) types.RdmaDeviceSpec {
	return &rdmaDeviceSpec{rdmaDevs: rdmaDevs}
}

func (rf *rdmaDeviceSpec) Get(pciAddress string) []*pluginapi.DeviceSpec {
	rdmaDevices := utils.GetRdmaDevices(pciAddress)
	deviceSpec := make([]*pluginapi.DeviceSpec, 0, len(rdmaDevices))
	for _, device := range rdmaDevices {
		deviceSpec = append(deviceSpec, &pluginapi.DeviceSpec{
			HostPath:      device,
			ContainerPath: device,
			Permissions:   "rwm"})
	}

	return deviceSpec
}

func (rf *rdmaDeviceSpec) VerifyRdmaSpec(rdmaDevSpecs []*pluginapi.DeviceSpec) error {
	for _, rdmaDev := range rf.rdmaDevs {
		if !containsRdmaDev(rdmaDevSpecs, rdmaDev) {
			return fmt.Errorf("RDMA device %q not found", rdmaDev)
		}
	}

	return nil
}

func containsRdmaDev(devSpecs []*pluginapi.DeviceSpec, rdmaDev string) bool {
	for _, devSpec := range devSpecs {
		_, devSpecName := path.Split(devSpec.HostPath)
		if strings.Contains(devSpecName, rdmaDev) {
			return true
		}
	}

	return false
}

func compileRdmaDeviceAllowlist(patterns []string) ([]*regexp.Regexp, error) {
	if patterns == nil {
		return nil, nil
	}

	allowlist := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		if _, err := regexp.Compile(pattern); err != nil {
			return nil, fmt.Errorf("invalid RDMA device allowlist pattern %q: %w", pattern, err)
		}

		// The standalone compile above prevents unmatched syntax from escaping
		// this group; the second compile makes complete-basename matching part
		// of the expression so alternatives retain normal regex semantics.
		compiled, err := regexp.Compile("^(?:" + pattern + ")$")
		if err != nil {
			return nil, fmt.Errorf("invalid RDMA device allowlist pattern %q: %w", pattern, err)
		}
		allowlist = append(allowlist, compiled)
	}

	return allowlist, nil
}

func filterRdmaDeviceSpecs(
	deviceSpecs []*pluginapi.DeviceSpec, allowlist []*regexp.Regexp,
) []*pluginapi.DeviceSpec {
	if allowlist == nil {
		return deviceSpecs
	}

	filtered := make([]*pluginapi.DeviceSpec, 0, len(deviceSpecs))
	for _, deviceSpec := range deviceSpecs {
		if deviceSpec == nil || deviceSpec.HostPath != deviceSpec.ContainerPath {
			continue
		}
		deviceName := path.Base(deviceSpec.HostPath)
		for _, allowed := range allowlist {
			if allowed.MatchString(deviceName) {
				filtered = append(filtered, deviceSpec)
				break
			}
		}
	}

	return filtered
}

func filterRdmaDevicesForAllocation(
	devices []types.PciNetDevice, allowlist []*regexp.Regexp,
) []types.PciNetDevice {
	if allowlist == nil {
		return devices
	}

	filtered := make([]types.PciNetDevice, 0, len(devices))
	for _, device := range devices {
		filtered = append(filtered, &allocationPciNetDevice{
			PciNetDevice: device,
			rdmaSpec:     filterRdmaDeviceSpecs(device.GetRdmaSpec(), allowlist),
		})
	}

	return filtered
}

func (device *allocationPciNetDevice) GetRdmaSpec() []*pluginapi.DeviceSpec {
	return device.rdmaSpec
}
