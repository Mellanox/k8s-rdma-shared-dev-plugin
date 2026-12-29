// Copyright 2026 CoreWeave, Inc.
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
	"encoding/json"
	"path/filepath"

	"github.com/Mellanox/k8s-rdma-shared-dev-plugin/pkg/types"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

var _ = Describe("RDMA device allocation allowlist", func() {
	var discovered []*pluginapi.DeviceSpec

	BeforeEach(func() {
		discovered = []*pluginapi.DeviceSpec{
			{HostPath: "/dev/infiniband/rdma_cm", ContainerPath: "/dev/infiniband/rdma_cm"},
			{HostPath: "/dev/infiniband/uverbs0", ContainerPath: "/dev/infiniband/uverbs0"},
			{HostPath: "/dev/infiniband/uverbs12", ContainerPath: "/dev/infiniband/uverbs12"},
			{HostPath: "/dev/infiniband/umad0", ContainerPath: "/dev/infiniband/umad0"},
			{HostPath: "/dev/infiniband/issm0", ContainerPath: "/dev/infiniband/issm0"},
			{HostPath: "/dev/infiniband/future_mgmt0", ContainerPath: "/dev/infiniband/future_mgmt0"},
			{HostPath: "/dev/infiniband/uverbs1", ContainerPath: "/dev/infiniband/umad1"},
			nil,
		}
	})

	It("keeps discovery verification unchanged while filtering allocation", func() {
		verifier := NewRdmaDeviceSpec(requiredRdmaDevices)
		Expect(verifier.VerifyRdmaSpec(discovered)).To(Succeed())

		allowlist, err := compileRdmaDeviceAllowlist([]string{"rdma_cm", `uverbs[0-9]+`})
		Expect(err).NotTo(HaveOccurred())
		allocated := filterRdmaDeviceSpecs(discovered, allowlist)

		Expect(allocated).To(HaveLen(3))
		Expect(filepath.Base(allocated[0].HostPath)).To(Equal("rdma_cm"))
		Expect(filepath.Base(allocated[1].HostPath)).To(Equal("uverbs0"))
		Expect(filepath.Base(allocated[2].HostPath)).To(Equal("uverbs12"))
		Expect(discovered).To(HaveLen(8), "filtering allocation must not alter discovery")
		Expect(verifier.VerifyRdmaSpec(allocated)).To(MatchError(`RDMA device "umad" not found`))
	})

	It("matches the complete device basename", func() {
		allowlist, err := compileRdmaDeviceAllowlist([]string{"rdma_cm", `uverbs[0-9]+`})
		Expect(err).NotTo(HaveOccurred())

		input := []*pluginapi.DeviceSpec{
			{
				HostPath:      "/dev/infiniband/not-rdma_cm",
				ContainerPath: "/dev/infiniband/not-rdma_cm",
			},
			{
				HostPath:      "/dev/infiniband/rdma_cm0",
				ContainerPath: "/dev/infiniband/rdma_cm0",
			},
			{
				HostPath:      "/dev/infiniband/uverbs",
				ContainerPath: "/dev/infiniband/uverbs",
			},
			{
				HostPath:      "/dev/infiniband/uverbs0-extra",
				ContainerPath: "/dev/infiniband/uverbs0-extra",
			},
		}
		Expect(filterRdmaDeviceSpecs(input, allowlist)).To(BeEmpty())
	})

	It("distinguishes an omitted allowlist from an explicit empty allowlist", func() {
		omitted, err := compileRdmaDeviceAllowlist(nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(omitted).To(BeNil())
		Expect(filterRdmaDeviceSpecs(discovered, omitted)).To(Equal(discovered))

		empty, err := compileRdmaDeviceAllowlist([]string{})
		Expect(err).NotTo(HaveOccurred())
		Expect(empty).NotTo(BeNil())
		Expect(filterRdmaDeviceSpecs(discovered, empty)).To(BeEmpty())
	})

	It("preserves an explicit empty allowlist when serializing config", func() {
		raw, err := json.Marshal(types.UserConfig{RdmaDeviceAllowlist: []string{}})
		Expect(err).NotTo(HaveOccurred())
		Expect(raw).To(MatchJSON(`{
			"resourceName": "",
			"resourcePrefix": "",
			"rdmaHcaMax": 0,
			"rdmaDeviceAllowlist": [],
			"devices": null,
			"selectors": {}
		}`))
	})

	It("does not allow a pattern to escape complete-basename matching", func() {
		_, err := compileRdmaDeviceAllowlist([]string{`rdma_cm)$|(?:.*`})
		Expect(err).To(MatchError(ContainSubstring(
			`invalid RDMA device allowlist pattern "rdma_cm)$|(?:.*"`,
		)))
	})

	It("preserves alternatives while matching the complete basename", func() {
		allowlist, err := compileRdmaDeviceAllowlist([]string{`rdma_cm|uverbs[0-9]+`})
		Expect(err).NotTo(HaveOccurred())

		allocated := filterRdmaDeviceSpecs(discovered, allowlist)
		Expect(allocated).To(HaveLen(3))
		Expect(filepath.Base(allocated[0].HostPath)).To(Equal("rdma_cm"))
		Expect(filepath.Base(allocated[1].HostPath)).To(Equal("uverbs0"))
		Expect(filepath.Base(allocated[2].HostPath)).To(Equal("uverbs12"))
	})

	It("rejects an invalid regular expression", func() {
		_, err := compileRdmaDeviceAllowlist([]string{"["})
		Expect(err).To(MatchError(ContainSubstring(`invalid RDMA device allowlist pattern "["`)))
	})
})
