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

/*----------------------------------------------------

  2023 NVIDIA CORPORATION & AFFILIATES

  Licensed under the Apache License, Version 2.0 (the License);
  you may not use this file except in compliance with the License.
  You may obtain a copy of the License at

      http://www.apache.org/licenses/LICENSE-2.0

  Unless required by applicable law or agreed to in writing, software
  distributed under the License is distributed on an AS IS BASIS,
  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
  See the License for the specific language governing permissions and
  limitations under the License.

----------------------------------------------------*/

package resources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	cdiMocks "github.com/Mellanox/k8s-rdma-shared-dev-plugin/pkg/cdi/mocks"
	"github.com/Mellanox/k8s-rdma-shared-dev-plugin/pkg/types"
	"github.com/Mellanox/k8s-rdma-shared-dev-plugin/pkg/types/mocks"
	"github.com/Mellanox/k8s-rdma-shared-dev-plugin/pkg/utils"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
	registerapi "k8s.io/kubelet/pkg/apis/pluginregistration/v1"
)

const (
	fakeNetDevicePath = "sys/class/net/ib0/"
)

var (
	activeSockDir     = "/var/lib/kubelet/plugins_registry"
	deprecatedSockDir = "/var/lib/kubelet/device-plugins"
)

type devPluginListAndWatchServerMock struct {
	grpc.ServerStream
	devices []*pluginapi.Device
	ctx     context.Context
}

func (x *devPluginListAndWatchServerMock) Send(m *pluginapi.ListAndWatchResponse) error {
	x.devices = m.Devices
	return nil
}

func (x *devPluginListAndWatchServerMock) Context() context.Context {
	return x.ctx
}

func (x *devPluginListAndWatchServerMock) SetContext(ctx context.Context) {
	x.ctx = ctx
}

var _ = Describe("resourceServer tests", func() {
	fakeDeviceSpec := []*pluginapi.DeviceSpec{{HostPath: "fake", ContainerPath: "fake"}}
	fakePciDevice := mocks.NewMockPciNetDevice(GinkgoT())
	fakePciDevice.On("GetRdmaSpec").Return(fakeDeviceSpec)
	fakeDeviceList := []types.PciNetDevice{fakePciDevice}
	Context("newResourcesServer", func() {
		It("server with plugin watcher enabled", func() {
			fs := utils.FakeFilesystem{
				Dirs:     []string{fakeNetDevicePath},
				Symlinks: map[string]string{path.Join(fakeNetDevicePath, "device"): "../../../0000:02:00.0"},
			}
			defer fs.Use()()
			conf := &types.UserConfig{ResourceName: "test_server", ResourcePrefix: "rdma", RdmaHcaMax: 100}
			rs, err := newResourceServer(conf, fakeDeviceList, "/var/lib/kubelet", true, false, "", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(rs.resourceName).To(Equal("rdma/test_server"))
			Expect(rs.socketName).To(Equal("test_server.sock"))
			Expect(rs.socketPath).To(Equal(path.Join(activeSockDir, "test_server.sock")))
			Expect(rs.watchMode).To(Equal(true))
			Expect(len(rs.devs)).To(Equal(100))
		})
		It("server with plugin watcher enabled with 0 resources", func() {
			fs := utils.FakeFilesystem{
				Dirs:     []string{fakeNetDevicePath},
				Symlinks: map[string]string{path.Join(fakeNetDevicePath, "device"): "../../../0000:02:00.0"},
			}
			defer fs.Use()()
			conf := &types.UserConfig{ResourceName: "test_server", ResourcePrefix: "rdma", RdmaHcaMax: 0}
			rs, err := newResourceServer(conf, fakeDeviceList, "/var/lib/kubelet", true, false, "", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(rs.resourceName).To(Equal("rdma/test_server"))
			Expect(rs.socketName).To(Equal("test_server.sock"))
			Expect(rs.socketPath).To(Equal(path.Join(activeSockDir, "test_server.sock")))
			Expect(rs.watchMode).To(Equal(true))
			Expect(len(rs.devs)).To(Equal(0))
		})
		It("server with no RDMA resources", func() {
			fs := utils.FakeFilesystem{
				Dirs:     []string{fakeNetDevicePath},
				Symlinks: map[string]string{path.Join(fakeNetDevicePath, "device"): "../../../0000:02:00.0"},
			}
			defer fs.Use()()
			conf := &types.UserConfig{ResourceName: "test_server", ResourcePrefix: "rdma", RdmaHcaMax: 100}
			fakePciDevice := mocks.NewMockPciNetDevice(GinkgoT())
			fakePciDevice.On("GetRdmaSpec").Return([]*pluginapi.DeviceSpec{})
			fakePciDevice.On("GetPciAddr").Return("0000:02:00.0")
			deviceList := []types.PciNetDevice{fakePciDevice}
			rs, err := newResourceServer(conf, deviceList, "/var/lib/kubelet", true, false, "", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(rs.resourceName).To(Equal("rdma/test_server"))
			Expect(rs.socketName).To(Equal("test_server.sock"))
			Expect(rs.socketPath).To(Equal(path.Join(activeSockDir, "test_server.sock")))
			Expect(rs.watchMode).To(Equal(true))
			Expect(len(rs.devs)).To(Equal(0))
		})
		It("server with plugin watcher disabled", func() {
			fs := utils.FakeFilesystem{
				Dirs:     []string{fakeNetDevicePath},
				Symlinks: map[string]string{path.Join(fakeNetDevicePath, "device"): "../../../0000:02:00.0"},
			}
			defer fs.Use()()
			conf := &types.UserConfig{ResourceName: "test_server", ResourcePrefix: "rdma", RdmaHcaMax: 100}
			rs, err := newResourceServer(conf, fakeDeviceList, "/var/lib/kubelet", false, false, "", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(rs.resourceName).To(Equal("rdma/test_server"))
			Expect(rs.socketName).To(Equal("test_server.sock"))
			Expect(rs.socketPath).To(Equal(path.Join(deprecatedSockDir, "test_server.sock")))
			Expect(rs.watchMode).To(Equal(false))
			Expect(len(rs.devs)).To(Equal(100))
		})
		It("server with plugin watcher disabled with 0 resources", func() {
			fs := utils.FakeFilesystem{
				Dirs:     []string{fakeNetDevicePath},
				Symlinks: map[string]string{path.Join(fakeNetDevicePath, "device"): "../../../0000:02:00.0"},
			}
			defer fs.Use()()
			conf := &types.UserConfig{ResourceName: "test_server", ResourcePrefix: "rdma", RdmaHcaMax: 0}
			rs, err := newResourceServer(conf, fakeDeviceList, "/var/lib/kubelet", false, false, "", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(rs.resourceName).To(Equal("rdma/test_server"))
			Expect(rs.socketName).To(Equal("test_server.sock"))
			Expect(rs.socketPath).To(Equal(path.Join(deprecatedSockDir, "test_server.sock")))
			Expect(rs.watchMode).To(Equal(false))
			Expect(len(rs.devs)).To(Equal(0))
		})
		It("applies the RDMA device allowlist only to allocation", func() {
			discovered := []*pluginapi.DeviceSpec{
				{HostPath: "/dev/infiniband/rdma_cm", ContainerPath: "/dev/infiniband/rdma_cm"},
				{HostPath: "/dev/infiniband/uverbs0", ContainerPath: "/dev/infiniband/uverbs0"},
				{HostPath: "/dev/infiniband/umad0", ContainerPath: "/dev/infiniband/umad0"},
				{HostPath: "/dev/infiniband/issm0", ContainerPath: "/dev/infiniband/issm0"},
			}
			device := mocks.NewMockPciNetDevice(GinkgoT())
			device.On("GetRdmaSpec").Return(discovered)
			conf := &types.UserConfig{
				ResourceName:        "test_server",
				ResourcePrefix:      "rdma",
				RdmaHcaMax:          100,
				RdmaDeviceAllowlist: []string{"rdma_cm", `uverbs[0-9]+`},
			}

			obj, err := newResourceServer(
				conf, []types.PciNetDevice{device}, "/var/lib/kubelet", true, false, "", "")
			Expect(err).NotTo(HaveOccurred())
			rs := obj

			Expect(rs.deviceSpec).To(ConsistOf(
				&pluginapi.DeviceSpec{
					HostPath:      "/dev/infiniband/rdma_cm",
					ContainerPath: "/dev/infiniband/rdma_cm",
				},
				&pluginapi.DeviceSpec{
					HostPath:      "/dev/infiniband/uverbs0",
					ContainerPath: "/dev/infiniband/uverbs0",
				},
			))
			Expect(discovered).To(HaveLen(4), "server construction must not alter discovery")
			Expect(rs.pciDevices[0].GetRdmaSpec()).To(Equal(rs.deviceSpec),
				"CDI and direct allocation must expose the same filtered devices")
		})
		It("allocates no character devices for an explicit empty allowlist", func() {
			device := mocks.NewMockPciNetDevice(GinkgoT())
			device.On("GetRdmaSpec").Return(fakeDeviceSpec)
			device.On("GetPciAddr").Return("0000:02:00.0")
			conf := &types.UserConfig{
				ResourceName:        "test_server",
				ResourcePrefix:      "rdma",
				RdmaHcaMax:          100,
				RdmaDeviceAllowlist: []string{},
			}

			obj, err := newResourceServer(
				conf, []types.PciNetDevice{device}, "/var/lib/kubelet", true, false, "", "")
			Expect(err).NotTo(HaveOccurred())
			rs := obj

			Expect(rs.deviceSpec).To(BeEmpty())
			Expect(rs.devs).To(BeEmpty())
			Expect(rs.pciDevices).To(HaveLen(1))
			Expect(rs.pciDevices[0].GetRdmaSpec()).To(BeEmpty())
		})
		It("server with plugin with invalid max number of resources", func() {
			conf := &types.UserConfig{ResourceName: "test_server", ResourcePrefix: "rdma", RdmaHcaMax: -100}
			rs, err := newResourceServer(conf, fakeDeviceList, "/var/lib/kubelet", true, false, "", "")
			Expect(err).To(HaveOccurred())
			Expect(rs).To(BeNil())
		})
	})
	Context("Start", func() {
		It("start server with plugin watcher enabled", func() {
			grpcServer := grpc.NewServer([]grpc.ServerOption{}...)
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("GetServer", mock.Anything).Return(grpcServer)
			rsc.On("CreateServer").Return()
			rsc.On("Listen", mock.Anything, mock.Anything).Return(nil, nil)
			rsc.On("Serve", mock.Anything).Return()
			rsc.On("GetClientConn", mock.Anything).Return(nil, nil)
			rsc.On("Close", mock.Anything).Return()
			rs := resourceServer{watchMode: true, rsConnector: rsc}
			err := rs.Start()
			Expect(err).ToNot(HaveOccurred())
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
		It("start server with plugin watcher disabled", func() {
			grpcServer := grpc.NewServer([]grpc.ServerOption{}...)
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("GetServer", mock.Anything).Return(grpcServer)
			rsc.On("CreateServer").Return()
			rsc.On("Listen", mock.Anything, mock.Anything).Return(nil, nil)
			rsc.On("Serve", mock.Anything).Return()
			rsc.On("GetClientConn", mock.Anything).Return(nil, nil)
			rsc.On("Close", mock.Anything).Return()
			rsc.On("Register", mock.Anything, mock.Anything).Return(nil)
			rs := resourceServer{watchMode: false, rsConnector: rsc}
			err := rs.Start()
			Expect(err).ToNot(HaveOccurred())
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
		It("start server with failing to listen to socket", func() {
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("CreateServer").Return()
			rsc.On("Listen", mock.Anything, mock.Anything).Return(nil, errors.New("failed"))
			rs := resourceServer{rsConnector: rsc}
			err := rs.Start()
			Expect(err).To(HaveOccurred())
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
		It("start server with plugin failed to get grpc client connection", func() {
			grpcServer := grpc.NewServer([]grpc.ServerOption{}...)
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("GetServer", mock.Anything).Return(grpcServer)
			rsc.On("CreateServer").Return()
			rsc.On("Listen", mock.Anything, mock.Anything).Return(nil, nil)
			rsc.On("Serve", mock.Anything).Return()
			rsc.On("GetClientConn", mock.Anything).Return(nil, errors.New("failed"))
			rs := resourceServer{rsConnector: rsc}
			err := rs.Start()
			Expect(err).To(HaveOccurred())
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
		It("start server with plugin watcher disabled failed to register", func() {
			grpcServer := grpc.NewServer([]grpc.ServerOption{}...)
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("GetServer", mock.Anything).Return(grpcServer)
			rsc.On("CreateServer").Return()
			rsc.On("Listen", mock.Anything, mock.Anything).Return(nil, nil)
			rsc.On("Serve", mock.Anything).Return()
			rsc.On("GetClientConn", mock.Anything).Return(nil, nil)
			rsc.On("Close", mock.Anything).Return()
			rsc.On("Stop").Return()
			rsc.On("Register", mock.Anything, mock.Anything).Return(errors.New("failed"))
			rs := resourceServer{watchMode: false, rsConnector: rsc}
			err := rs.Start()
			Expect(err).To(HaveOccurred())
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
	})
	Context("Stop", func() {
		It("stop server with correct parameters with watch mode enabled", func() {
			grpcServer := grpc.NewServer([]grpc.ServerOption{}...)
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("DeleteServer").Return()
			rsc.On("GetServer").Return(grpcServer)
			rsc.On("Stop").Return()

			rs := resourceServer{
				rsConnector: rsc,
				watchMode:   true,
			}

			err := rs.Stop()
			Expect(err).ToNot(HaveOccurred())
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
		It("stop server with correct parameters with watch mode disabled", func() {
			grpcServer := grpc.NewServer([]grpc.ServerOption{}...)
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("DeleteServer").Return()
			rsc.On("GetServer").Return(grpcServer)
			rsc.On("Stop").Return()

			stopWatcher := make(chan bool)
			rs := resourceServer{
				rsConnector: rsc,
				watchMode:   false,
				stopWatcher: stopWatcher,
			}
			// Dummy listener to stopWatcher to not block the test and fail
			go func() {
				stop := <-rs.stopWatcher
				Expect(stop).To(BeTrue())
			}()

			err := rs.Stop()
			Expect(err).ToNot(HaveOccurred())
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
		It("stop non existing server", func() {
			rs := resourceServer{}
			err := rs.Stop()
			Expect(err).ToNot(HaveOccurred())
		})
	})
	Context("Restart", func() {
		It("Restart server with correct parameters", func() {
			grpcServer := grpc.NewServer([]grpc.ServerOption{}...)
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("GetServer", mock.Anything).Return(grpcServer)
			rsc.On("CreateServer").Return()
			rsc.On("DeleteServer").Return()
			rsc.On("Stop").Return()
			rsc.On("Listen", mock.Anything, mock.Anything).Return(nil, errors.New("failed in restart"))

			rs := resourceServer{
				watchMode:   true,
				rsConnector: rsc,
			}

			err := rs.Restart()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(Equal("failed in restart"))
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
		It("Failed to restart server with no grpc server", func() {
			rs := resourceServer{
				watchMode: true,
			}

			err := rs.Restart()
			Expect(err).To(HaveOccurred())
		})
		It("Failed to restart server", func() {
			grpcServer := grpc.NewServer([]grpc.ServerOption{}...)
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("GetServer", mock.Anything).Return(grpcServer)
			rsc.On("Stop").Return()
			rsc.On("DeleteServer").Return()
			rsc.On("CreateServer").Return()
			rsc.On("Listen", mock.Anything, mock.Anything).Return(nil, nil)
			rsc.On("Serve", mock.Anything).Return()
			rsc.On("GetClientConn", mock.Anything).Return(nil, errors.New("error"))

			rs := resourceServer{
				watchMode:   true,
				rsConnector: rsc,
			}

			err := rs.Restart()
			Expect(err).To(HaveOccurred())
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
	})
	Context("Watch", func() {
		fakeSocketName := "fake.socket"
		var fakeSocketPath string
		var fs utils.FakeFilesystem
		deprecatedSockDirBackup := deprecatedSockDir
		var cleanTemp func()
		BeforeEach(func() {
			fs = utils.FakeFilesystem{
				Files: map[string][]byte{fakeSocketName: []byte("")},
			}
			cleanTemp = fs.Use()
			deprecatedSockDir = fs.RootDir
			fakeSocketPath = path.Join(fs.RootDir, fakeSocketName)
		})
		AfterEach(func() {
			cleanTemp()
			deprecatedSockDir = deprecatedSockDirBackup
		})
		It("Watch socket then stop watcher", func() {
			rs := resourceServer{
				socketName:  fakeSocketName,
				socketPath:  fakeSocketPath,
				stopWatcher: make(chan bool),
			}
			go func() {
				rs.stopWatcher <- true
			}()
			rs.Watch()
		})
		It("Watch socket and send notification to restart successfully", func() {
			grpcServer := grpc.NewServer([]grpc.ServerOption{}...)
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("GetServer", mock.Anything).Return(grpcServer)
			rsc.On("CreateServer").Return()
			rsc.On("DeleteServer").Return()
			rsc.On("Listen", mock.Anything, mock.Anything).Return(nil, nil)
			rsc.On("Serve", mock.Anything).Return()
			rsc.On("GetClientConn", mock.Anything).Return(nil, nil)
			rsc.On("Stop").Return()
			rsc.On("Close", mock.Anything).Return()

			rs := resourceServer{
				watchMode:   true,
				rsConnector: rsc,
				socketName:  fakeSocketName,
				socketPath:  "fake deleted",
				stopWatcher: make(chan bool),
			}
			go func() {
				time.Sleep(50 * time.Millisecond)
				rs.stopWatcher <- true
			}()
			rs.Watch()
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
	})
	Context("ListAndWatch", func() {
		It("Get devices of plugin and change device status", func() {
			fs := utils.FakeFilesystem{
				Dirs:     []string{fakeNetDevicePath},
				Symlinks: map[string]string{path.Join(fakeNetDevicePath, "device"): "../../../0000:02:00.0"},
			}
			defer fs.Use()()
			conf := &types.UserConfig{RdmaHcaMax: 100, ResourcePrefix: "rdma", ResourceName: "fake"}
			rs, err := newResourceServer(conf, fakeDeviceList, "/var/lib/kubelet", true, false, "", "")
			Expect(err).ToNot(HaveOccurred())

			rs.health = make(chan *pluginapi.Device)
			ctx, cancel := context.WithCancel(context.Background())
			s := &devPluginListAndWatchServerMock{}
			s.SetContext(ctx)

			// report unhealthy devices then cancel context
			go func() {
				rs.health <- rs.devs[5]
				// Make sure that health call before the stop
				time.Sleep(1 * time.Millisecond)
				cancel()
			}()

			err = rs.ListAndWatch(nil, s)
			Expect(err).ToNot(HaveOccurred())
			Expect(s.devices).To(Equal(rs.devs))
			Expect(len(s.devices)).To(Equal(100))
			Expect(s.devices[5].Health).To(Equal(pluginapi.Unhealthy))
		})
		It("Ensure that CDI spec is updated on ListAndWatch call", func() {
			fs := utils.FakeFilesystem{
				Dirs:     []string{fakeNetDevicePath},
				Symlinks: map[string]string{path.Join(fakeNetDevicePath, "device"): "../../../0000:02:00.0"},
			}
			defer fs.Use()()
			conf := &types.UserConfig{RdmaHcaMax: 1, ResourcePrefix: "rdma", ResourceName: "fake"}
			rs, err := newResourceServer(conf, fakeDeviceList, "/var/lib/kubelet", true, true, "", "")
			Expect(err).ToNot(HaveOccurred())

			cdi := &cdiMocks.CDI{}
			cdi.On("CreateCDISpec", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
			rs.cdi = cdi

			ctx, cancel := context.WithCancel(context.Background())
			s := &devPluginListAndWatchServerMock{}
			s.SetContext(ctx)

			cancel()

			err = rs.ListAndWatch(nil, s)
			cdi.AssertCalled(GinkgoT(), "CreateCDISpec",
				mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
			Expect(err).ToNot(HaveOccurred())
		})
		It("Stop ListAndWatch when stream is closed", func() {
			rs := resourceServer{resourceName: "fake", socketName: "fake.sock"}
			s := &devPluginListAndWatchServerMock{}
			ctx, cancel := context.WithCancel(context.Background())
			s.SetContext(ctx)
			go func() {
				cancel()
			}()
			err := rs.ListAndWatch(nil, s)
			Expect(err).ToNot(HaveOccurred())
		})
	})
	Context("Allocate", func() {
		It("Allocate resource", func() {
			rs := resourceServer{resourceName: "fake", socketName: "fake.sock"}
			req := &pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{nil, nil},
			}
			res, err := rs.Allocate(context.TODO(), req)
			Expect(err).ToNot(HaveOccurred())
			Expect(len(res.ContainerResponses)).To(Equal(2))
		})
		It("Allocate calls CDI when configured", func() {
			rs := resourceServer{
				resourceName: "fake", socketName: "fake.sock", useCdi: true,
				cdiSpecName: "pool", cdiResourceName: "annotation-pool",
			}
			req := &pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{nil, nil},
			}
			cdi := &cdiMocks.CDI{}
			cdi.On("CreateContainerAnnotations",
				mock.Anything, mock.Anything, mock.Anything, "pool", "annotation-pool").Return(nil, nil)
			rs.cdi = cdi
			_, err := rs.Allocate(context.TODO(), req)
			Expect(err).ToNot(HaveOccurred())
			cdi.AssertCalled(GinkgoT(), "CreateContainerAnnotations",
				mock.Anything, mock.Anything, mock.Anything, "pool", "annotation-pool")
		})
	})
	Context("GetInfo", func() {
		It("GetInfo of plugin", func() {
			rs := resourceServer{activeSockDir: activeSockDir, resourceName: "fake", socketName: "fake.sock"}
			resp, err := rs.GetInfo(context.TODO(), nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(resp.Type).To(Equal(registerapi.DevicePlugin))
			Expect(resp.Name).To(Equal("fake"))
			Expect(resp.Endpoint).To(Equal(path.Join(activeSockDir, "fake.sock")))
		})
	})
	Context("NotifyRegistrationStatus", func() {
		It("NotifyRegistrationStatus with plugin registered", func() {
			regstat := &registerapi.RegistrationStatus{PluginRegistered: true}
			rs := resourceServer{socketName: "fake.sock"}
			_, err := rs.NotifyRegistrationStatus(context.TODO(), regstat)
			Expect(err).ToNot(HaveOccurred())
		})
		It("NotifyRegistrationStatus with plugin unregistered", func() {
			regstat := &registerapi.RegistrationStatus{PluginRegistered: false}
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			rsc.On("Stop").Return()
			rs := resourceServer{socketName: "fake.sock", rsConnector: rsc}
			_, err := rs.NotifyRegistrationStatus(context.TODO(), regstat)
			Expect(err).ToNot(HaveOccurred())
			rsc.AssertExpectations(testCallsAssertionReporter)
		})
	})
	Context("UpdateDevices", func() {
		It("should receive signal of updating resource", func() {
			rs := &resourceServer{
				updateResource: make(chan bool, 1),
				rdmaHcaMax:     10,
			}

			rs.UpdateDevices(fakeDeviceList)
			Expect(<-rs.updateResource).To(BeTrue())
			Expect(len(rs.deviceSpec)).To(Equal(1))
			Expect(len(rs.devs)).To(Equal(10))
		})
		It("resources not updated", func() {
			rs := &resourceServer{
				updateResource: make(chan bool),
				rdmaHcaMax:     10,
			}

			var emptyDevicesList []types.PciNetDevice
			rs.UpdateDevices(emptyDevicesList)
			Expect(len(rs.deviceSpec)).To(Equal(0))
			Expect(len(rs.devs)).To(Equal(0))
		})
		It("publishes new CDI identities only after writing their spec", func() {
			specs := []*pluginapi.DeviceSpec{{HostPath: "/dev/infiniband/uverbs0"}}
			current := mocks.NewMockPciNetDevice(GinkgoT())
			current.On("GetPciAddr").Return("0000:01:00.0")
			current.On("GetRdmaSpec").Return(specs).Maybe()
			next := mocks.NewMockPciNetDevice(GinkgoT())
			next.On("GetPciAddr").Return("0000:02:00.0")
			next.On("GetRdmaSpec").Return(specs).Maybe()

			cdi := &cdiMocks.CDI{}
			rs := &resourceServer{
				updateResource:  make(chan bool, 1),
				deviceSpec:      specs,
				pciDevices:      []types.PciNetDevice{current},
				useCdi:          true,
				cdi:             cdi,
				cdiResourceName: "test",
			}
			cdi.On("CreateCDISpec",
				mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
				Run(func(args mock.Arguments) {
					pending := args.Get(3).([]types.PciNetDevice)
					Expect(pending[0].GetPciAddr()).To(Equal("0000:02:00.0"))
					Expect(rs.pciDevices[0].GetPciAddr()).To(Equal("0000:01:00.0"))
				}).
				Return(nil).
				Once()

			rs.UpdateDevices([]types.PciNetDevice{next})

			Expect(rs.updateResource).To(Receive())
			Expect(rs.pciDevices[0].GetPciAddr()).To(Equal("0000:02:00.0"))
			cdi.AssertExpectations(GinkgoT())
		})
		It("retains the active CDI identities when writing the new spec fails", func() {
			specs := []*pluginapi.DeviceSpec{{HostPath: "/dev/infiniband/uverbs0"}}
			current := mocks.NewMockPciNetDevice(GinkgoT())
			current.On("GetPciAddr").Return("0000:01:00.0")
			current.On("GetRdmaSpec").Return(specs).Maybe()
			next := mocks.NewMockPciNetDevice(GinkgoT())
			next.On("GetPciAddr").Return("0000:02:00.0")
			next.On("GetRdmaSpec").Return(specs).Maybe()

			cdi := &cdiMocks.CDI{}
			cdi.On("CreateCDISpec",
				mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
				Return(errors.New("write failed")).
				Once()
			rs := &resourceServer{
				updateResource:  make(chan bool, 1),
				deviceSpec:      specs,
				pciDevices:      []types.PciNetDevice{current},
				useCdi:          true,
				cdi:             cdi,
				cdiResourceName: "test",
			}

			rs.UpdateDevices([]types.PciNetDevice{next})

			Consistently(rs.updateResource, 10*time.Millisecond).ShouldNot(Receive())
			Expect(rs.pciDevices[0].GetPciAddr()).To(Equal("0000:01:00.0"))
			cdi.AssertExpectations(GinkgoT())
		})
	})
	Context("devicesChanged", func() {
		It("device is present and did not change", func() {
			deviceList := []*pluginapi.DeviceSpec{{HostPath: "/foo/bar"}}
			newDeviceList := []*pluginapi.DeviceSpec{{HostPath: "/foo/bar"}}
			changed := devicesChanged(deviceList, newDeviceList)
			Expect(changed).To(BeFalse())
		})
		It("device changed - num of devices in deviceList", func() {
			deviceList := []*pluginapi.DeviceSpec{{HostPath: "/foo/bar"}}
			newDeviceList := []*pluginapi.DeviceSpec{{HostPath: "/foo/bar"}, {HostPath: "/foo/bar2"}}
			changed := devicesChanged(deviceList, newDeviceList)
			Expect(changed).To(BeTrue())
		})
		It("device changed - mounts changed for one of the devices in the deviceList", func() {
			deviceList := []*pluginapi.DeviceSpec{{HostPath: "/foo/bar"}}
			newDeviceList := []*pluginapi.DeviceSpec{{HostPath: "/foo/bar2"}}
			changed := devicesChanged(deviceList, newDeviceList)
			Expect(changed).To(BeTrue())
		})
	})
	Context("pciDevicesChanged", func() {
		newDevice := func(pciAddress string, specs []*pluginapi.DeviceSpec) types.PciNetDevice {
			device := mocks.NewMockPciNetDevice(GinkgoT())
			device.On("GetPciAddr").Return(pciAddress)
			device.On("GetRdmaSpec").Return(specs).Maybe()
			return device
		}

		It("does not report identical CDI device groups as changed", func() {
			specs := []*pluginapi.DeviceSpec{{HostPath: "/dev/infiniband/uverbs0"}}
			current := []types.PciNetDevice{newDevice("0000:01:00.0", specs)}
			next := []types.PciNetDevice{newDevice("0000:01:00.0", specs)}

			Expect(pciDevicesChanged(current, next)).To(BeFalse())
		})

		It("detects a PCI identity change with stable character-device paths", func() {
			specs := []*pluginapi.DeviceSpec{{HostPath: "/dev/infiniband/uverbs0"}}
			current := []types.PciNetDevice{newDevice("0000:01:00.0", specs)}
			next := []types.PciNetDevice{newDevice("0000:02:00.0", specs)}

			Expect(pciDevicesChanged(current, next)).To(BeTrue())
		})

		It("detects regrouped character devices under the same PCI identity", func() {
			current := []types.PciNetDevice{newDevice(
				"0000:01:00.0",
				[]*pluginapi.DeviceSpec{{HostPath: "/dev/infiniband/uverbs0"}},
			)}
			next := []types.PciNetDevice{newDevice(
				"0000:01:00.0",
				[]*pluginapi.DeviceSpec{{HostPath: "/dev/infiniband/uverbs1"}},
			)}

			Expect(pciDevicesChanged(current, next)).To(BeTrue())
		})
	})
	DescribeTable("registering with Kubelet",
		func(shouldRunServer, shouldEnablePluginWatch, shouldServerFail, shouldFail bool) {
			fs := &utils.FakeFilesystem{
				Dirs: []string{kubeletPluginRegistry, deprecatedPluginRegistry},
			}
			defer fs.Use()()

			// Use faked dir as socket dir
			activeSockDirBackup := activeSockDir
			deprecatedSockDirBackup := deprecatedSockDir

			deprecatedSockDir = path.Join(fs.RootDir, deprecatedPluginRegistry)
			activeSockDir = path.Join(fs.RootDir, kubeletPluginRegistry)

			defer func() {
				deprecatedSockDir = deprecatedSockDirBackup
				activeSockDir = activeSockDirBackup
			}()

			conf := &types.UserConfig{ResourceName: "fake_test", ResourcePrefix: "rdma", RdmaHcaMax: 100}
			rs, err := newResourceServer(conf, fakeDeviceList, fs.RootDir, shouldEnablePluginWatch, false, "", "")
			Expect(err).ToNot(HaveOccurred())
			if !shouldEnablePluginWatch {
				rs.deprecatedSockDir = deprecatedSockDir
				rs.socketPath = path.Join(deprecatedSockDir, rs.socketName)
			}

			registrationSockDir := deprecatedSockDir
			if shouldEnablePluginWatch {
				registrationSockDir = activeSockDir
			}
			registrationServer := createFakeRegistrationServer(registrationSockDir,
				"fake_test.sock", shouldServerFail, shouldEnablePluginWatch)

			if shouldRunServer {
				if shouldEnablePluginWatch {
					_ = rs.Start()
				} else {
					registrationServer.start()
				}
			}
			if shouldEnablePluginWatch {
				err = registrationServer.registerPlugin()
			} else {
				err = rs.register()
			}
			if shouldFail {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			if shouldRunServer {
				if shouldEnablePluginWatch {
					rs.rsConnector.Stop()
				} else {
					registrationServer.stop()
				}
			}
		},
		Entry("when can't connect to Kubelet should fail", false, false, true, true),
		Entry("when device plugin unable to register with Kubelet should fail", true, false, true, true),
		Entry("when Kubelet unable to register with device plugin should fail", true, true, true, true),
		Entry("successfully shouldn't fail", true, false, false, false),
		Entry("successfully shouldn't fail with plugin watcher enabled", true, true, false, false),
	)
	Describe("resource server lifecycle", func() {
		// integration-like test for the resource server (positive cases)
		var (
			fs                      *utils.FakeFilesystem
			activeSockDirBackup     string
			deprecatedSockDirBackup string
		)
		BeforeEach(func() {
			activeSockDirBackup = activeSockDir
			deprecatedSockDirBackup = deprecatedSockDir
			selectors := &types.Selectors{}
			err := json.Unmarshal([]byte(`{"deviceIDs": ["fakeid"]}`), selectors)
			Expect(err).NotTo(HaveOccurred())
			fs = &utils.FakeFilesystem{
				Dirs: []string{kubeletPluginRegistry, deprecatedPluginRegistry},
			}
		})
		AfterEach(func() {
			activeSockDir = activeSockDirBackup
			deprecatedSockDir = deprecatedSockDirBackup
		})
		Context("starting, restarting and stopping the resource server", func() {
			It("should not fail and messages should be received on the channels without watcher mode", func() {
				defer fs.Use()()
				// Use faked dir as socket dir
				deprecatedSockDir = path.Join(fs.RootDir, deprecatedPluginRegistry)

				conf := &types.UserConfig{ResourceName: "fakename", ResourcePrefix: "rdma", RdmaHcaMax: 100}
				rs, err := newResourceServer(conf, fakeDeviceList, fs.RootDir, false, false, "", "")
				Expect(err).ToNot(HaveOccurred())
				rs.deprecatedSockDir = deprecatedSockDir
				rs.socketPath = path.Join(deprecatedSockDir, rs.socketName)

				registrationServer := createFakeRegistrationServer(deprecatedSockDir,
					"fakename.sock", false, false)
				registrationServer.start()
				defer registrationServer.stop()

				err = rs.Start()
				Expect(err).NotTo(HaveOccurred())

				err = rs.Restart()
				Expect(err).NotTo(HaveOccurred())

				go func() {
					stop := <-rs.stopWatcher
					Expect(stop).To(BeTrue())
				}()

				err = rs.Stop()
				Expect(err).NotTo(HaveOccurred())
			})
			It("should not fail and messages should be received on the channels with watcher mode", func() {
				defer fs.Use()()
				// Use faked dir as socket dir
				activeSockDir = path.Join(fs.RootDir, kubeletPluginRegistry)

				conf := &types.UserConfig{ResourceName: "fakename", ResourcePrefix: "rdma", RdmaHcaMax: 100}
				rs, err := newResourceServer(conf, fakeDeviceList, fs.RootDir, true, false, "", "")
				Expect(err).ToNot(HaveOccurred())

				registrationServer := createFakeRegistrationServer(activeSockDir,
					"fakename.sock", false, true)

				err = rs.Start()
				Expect(err).NotTo(HaveOccurred())

				err = registrationServer.registerPlugin()
				Expect(err).NotTo(HaveOccurred())

				err = rs.Restart()
				Expect(err).NotTo(HaveOccurred())

				err = registrationServer.registerPlugin()
				Expect(err).NotTo(HaveOccurred())

				err = rs.Stop()
				Expect(err).NotTo(HaveOccurred())
			})
		})
		Context("starting, watching and stopping the resource server", func() {
			It("should not fail and messages should be received on the channels", func() {
				defer fs.Use()()
				// Use faked dir as socket dir
				deprecatedSockDir = path.Join(fs.RootDir, deprecatedPluginRegistry)

				conf := &types.UserConfig{ResourceName: "fakename", ResourcePrefix: "rdma", RdmaHcaMax: 100}
				rs, err := newResourceServer(conf, fakeDeviceList, fs.RootDir, false, false, "", "")
				Expect(err).ToNot(HaveOccurred())
				rs.deprecatedSockDir = deprecatedSockDir
				rs.socketPath = path.Join(deprecatedSockDir, rs.socketName)

				registrationServer := createFakeRegistrationServer(deprecatedSockDir,
					"fakename.sock", false, false)
				registrationServer.start()
				defer registrationServer.stop()

				err = rs.Start()
				Expect(err).NotTo(HaveOccurred())
				// run socket watcher in background as in real-life
				wg := sync.WaitGroup{}
				wg.Add(1)
				go func() {
					defer wg.Done()
					rs.Watch()
				}()

				err = rs.Stop()
				Expect(err).NotTo(HaveOccurred())
				wg.Wait()
			})
		})
	})

	Context("socket cleanup ownership", func() {
		It("removes the socket on cleanup when this server still owns the path", func() {
			dir, err := os.MkdirTemp("", "rdma-sock-own-*")
			Expect(err).NotTo(HaveOccurred())
			defer os.RemoveAll(dir)
			sockPath := filepath.Join(dir, "test.sock")

			ln, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())

			rs := &resourceServer{socketPath: sockPath}
			rs.recordSocketIDLocked(ln)
			Expect(rs.socketOwner).To(Equal(socketOwnerKnown))
			Expect(rs.socketIno).NotTo(BeZero())

			err = rs.cleanup()
			Expect(err).NotTo(HaveOccurred())
			_, err = os.Lstat(sockPath)
			Expect(os.IsNotExist(err)).To(BeTrue())
			Expect(rs.socketOwner).To(Equal(socketOwnerNone))
			Expect(rs.socketIno).To(BeZero())

			_ = ln.Close()
		})

		It("does not remove a superseded socket owned by another instance", func() {
			dir, err := os.MkdirTemp("", "rdma-sock-race-*")
			Expect(err).NotTo(HaveOccurred())
			defer os.RemoveAll(dir)
			sockPath := filepath.Join(dir, "test.sock")

			oldLn, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())

			oldRS := &resourceServer{socketPath: sockPath}
			oldRS.recordSocketIDLocked(oldLn)
			oldIno := oldRS.socketIno
			Expect(oldRS.socketOwner).To(Equal(socketOwnerKnown))
			Expect(oldIno).NotTo(BeZero())

			pathInoBefore, err := pathInode(sockPath)
			Expect(err).NotTo(HaveOccurred())

			// Replacement Start: reclaim pathname and bind a new socket.
			Expect(os.Remove(sockPath)).To(Succeed())
			newLn, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())

			pathInoAfter, err := pathInode(sockPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(pathInoAfter).NotTo(Equal(pathInoBefore))

			// Closing the old listener must not unlink the path either:
			// recordSocketIDLocked turns off unlink on close.
			Expect(oldLn.Close()).To(Succeed())
			_, err = os.Lstat(sockPath)
			Expect(err).NotTo(HaveOccurred())

			// Old Stop must not unlink the replacement's active socket.
			err = oldRS.cleanup()
			Expect(err).NotTo(HaveOccurred())
			Expect(oldRS.socketOwner).To(Equal(socketOwnerNone))
			Expect(oldRS.socketIno).To(BeZero())

			_, err = os.Lstat(sockPath)
			Expect(err).NotTo(HaveOccurred())
			pathInoFinal, err := pathInode(sockPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(pathInoFinal).To(Equal(pathInoAfter))

			Expect(newLn.Close()).To(Succeed())
		})

		It("real Stop keeps the socket a replacement instance has bound", func() {
			dir, err := os.MkdirTemp("", "rdma-sock-stop-*")
			Expect(err).NotTo(HaveOccurred())
			defer os.RemoveAll(dir)
			sockPath := filepath.Join(dir, "test.sock")

			oldRS := &resourceServer{
				resourceName: "rdma/test",
				socketName:   "test.sock",
				socketPath:   sockPath,
				watchMode:    true,
				stopWatcher:  make(chan bool),
				health:       make(chan *pluginapi.Device),
				rsConnector:  &resourcesServerPort{},
			}
			Expect(oldRS.Start()).To(Succeed())
			Expect(oldRS.socketOwner).To(Equal(socketOwnerKnown))

			// Replacement instance reclaims the path and binds its own socket.
			Expect(os.Remove(sockPath)).To(Succeed())
			newLn, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())
			defer newLn.Close()
			newIno, err := pathInode(sockPath)
			Expect(err).NotTo(HaveOccurred())

			// The outgoing instance stops through the real grpc server and
			// listener, which closes the old listener.
			Expect(oldRS.Stop()).To(Succeed())

			finalIno, err := pathInode(sockPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(finalIno).To(Equal(newIno))
			conn, err := net.Dial("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())
			_ = conn.Close()
		})

		It("real Stop removes its own socket when no replacement holds the path", func() {
			dir, err := os.MkdirTemp("", "rdma-sock-stop-own-*")
			Expect(err).NotTo(HaveOccurred())
			defer os.RemoveAll(dir)
			sockPath := filepath.Join(dir, "test.sock")

			rs := &resourceServer{
				resourceName: "rdma/test",
				socketName:   "test.sock",
				socketPath:   sockPath,
				watchMode:    true,
				stopWatcher:  make(chan bool),
				health:       make(chan *pluginapi.Device),
				rsConnector:  &resourcesServerPort{},
			}
			Expect(rs.Start()).To(Succeed())
			Expect(rs.Stop()).To(Succeed())
			_, err = os.Lstat(sockPath)
			Expect(os.IsNotExist(err)).To(BeTrue())
		})
	})

	Context("replacement binding after the outgoing ownership check", func() {
		It("Stop does not unlink a socket a replacement binds at the Stop boundary", func() {
			dir, err := os.MkdirTemp("", "rdma-sock-race-*")
			Expect(err).NotTo(HaveOccurred())
			defer os.RemoveAll(dir)
			sockPath := filepath.Join(dir, "test.sock")

			newRS := func(port types.ResourceServerPort) *resourceServer {
				return &resourceServer{
					resourceName: "rdma/test",
					socketName:   "test.sock",
					socketPath:   sockPath,
					watchMode:    true,
					stopWatcher:  make(chan bool),
					health:       make(chan *pluginapi.Device),
					rsConnector:  port,
				}
			}

			replacement := newRS(&resourcesServerPort{})
			replacementStarted := make(chan error, 1)
			oldPort := &stopHookServerPort{resourcesServerPort: &resourcesServerPort{}}
			oldRS := newRS(oldPort)
			Expect(oldRS.Start()).To(Succeed())
			Expect(oldRS.socketOwner).To(Equal(socketOwnerKnown))

			// The outgoing instance has already passed its ownership check
			// when its connector Stop runs. Start the replacement there, the
			// window the old instance's os.Remove used to race with, and
			// give it time to reclaim and bind before Stop returns.
			oldPort.onStop = func() {
				go func() { replacementStarted <- replacement.Start() }()
				select {
				case startErr := <-replacementStarted:
					replacementStarted <- startErr
				case <-time.After(300 * time.Millisecond):
				}
			}

			Expect(oldRS.Stop()).To(Succeed())
			Eventually(replacementStarted, 5*time.Second).Should(Receive(BeNil()))
			defer func() { _ = replacement.Stop() }()

			Expect(replacement.socketOwner).To(Equal(socketOwnerKnown))
			_, err = os.Lstat(sockPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(socketPathOwnedSolelyBy(sockPath, replacement.socketIno)).To(BeTrue())
			conn, err := net.Dial("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())
			_ = conn.Close()
		})
	})

	Context("Stop and the socket watcher", func() {
		It("does not hold lifecycleMu while signaling the watcher", func() {
			grpcServer := grpc.NewServer()
			rsc := mocks.NewMockResourceServerPort(GinkgoT())
			inStop := make(chan struct{})
			var once sync.Once
			rsc.On("GetServer").Return(grpcServer).Run(func(mock.Arguments) {
				once.Do(func() { close(inStop) })
			})
			rsc.On("Stop").Return()
			rsc.On("DeleteServer").Return()

			rs := &resourceServer{
				rsConnector: rsc,
				watchMode:   false,
				stopWatcher: make(chan bool),
			}

			// Mimic Watch: it has just found the socket path missing and
			// runs Restart, which takes lifecycleMu, before it gets back to
			// reading stopWatcher.
			watcherDone := make(chan struct{})
			go func() {
				defer close(watcherDone)
				<-inStop
				time.Sleep(100 * time.Millisecond)
				func() {
					rs.lifecycleMu.Lock()
					defer rs.lifecycleMu.Unlock()
				}()
				<-rs.stopWatcher
			}()

			stopDone := make(chan error, 1)
			go func() { stopDone <- rs.Stop() }()

			Eventually(stopDone, 5*time.Second).Should(Receive(BeNil()))
			Eventually(watcherDone, 5*time.Second).Should(BeClosed())
		})
	})

	Context("socket cleanup ownership on start and rebind", func() {

		It("Start cleanup still reclaims a stale socket before Listen", func() {
			dir, err := os.MkdirTemp("", "rdma-sock-stale-*")
			Expect(err).NotTo(HaveOccurred())
			defer os.RemoveAll(dir)
			sockPath := filepath.Join(dir, "test.sock")

			stale, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())

			// socketOwnerNone: unconditional reclaim used by Start before Listen.
			rs := &resourceServer{socketPath: sockPath}
			err = rs.cleanup()
			Expect(err).NotTo(HaveOccurred())
			_, err = os.Lstat(sockPath)
			Expect(os.IsNotExist(err)).To(BeTrue())

			ln, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(ln.Close()).To(Succeed())
			_ = stale.Close()
		})

		It("updates ownership after rebind so Stop removes the new socket", func() {
			dir, err := os.MkdirTemp("", "rdma-sock-rebind-*")
			Expect(err).NotTo(HaveOccurred())
			defer os.RemoveAll(dir)
			sockPath := filepath.Join(dir, "test.sock")

			ln1, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())
			rs := &resourceServer{socketPath: sockPath}
			rs.recordSocketIDLocked(ln1)
			Expect(rs.socketOwner).To(Equal(socketOwnerKnown))
			Expect(rs.socketIno).NotTo(BeZero())

			// Same-process Restart path: Start clears ownership then force-reclaims.
			rs.lifecycleMu.Lock()
			rs.clearSocketOwnershipLocked()
			err = rs.cleanupLocked()
			rs.lifecycleMu.Unlock()
			Expect(err).NotTo(HaveOccurred())
			Expect(rs.socketOwner).To(Equal(socketOwnerNone))
			Expect(rs.socketIno).To(BeZero())
			_ = ln1.Close()

			ln2, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())
			rs.recordSocketIDLocked(ln2)
			Expect(rs.socketOwner).To(Equal(socketOwnerKnown))
			Expect(rs.socketIno).NotTo(BeZero())

			err = rs.cleanup()
			Expect(err).NotTo(HaveOccurred())
			_, err = os.Lstat(sockPath)
			Expect(os.IsNotExist(err)).To(BeTrue())
			Expect(rs.socketOwner).To(Equal(socketOwnerNone))
			Expect(rs.socketIno).To(BeZero())
			_ = ln2.Close()
		})

		It("refuses Stop remove when post-Listen ownership capture failed", func() {
			dir, err := os.MkdirTemp("", "rdma-sock-unknown-*")
			Expect(err).NotTo(HaveOccurred())
			defer os.RemoveAll(dir)
			sockPath := filepath.Join(dir, "test.sock")

			ln, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())
			defer ln.Close()

			rs := &resourceServer{socketPath: sockPath, socketOwner: socketOwnerUnknown}
			err = rs.cleanup()
			Expect(err).NotTo(HaveOccurred())
			Expect(rs.socketOwner).To(Equal(socketOwnerNone))

			_, err = os.Lstat(sockPath)
			Expect(err).NotTo(HaveOccurred())
		})

		It("records identity from the listener fd not a raced pathname", func() {
			dir, err := os.MkdirTemp("", "rdma-sock-listener-*")
			Expect(err).NotTo(HaveOccurred())
			defer os.RemoveAll(dir)
			sockPath := filepath.Join(dir, "test.sock")

			oldLn, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())

			rs := &resourceServer{socketPath: sockPath}
			rs.recordSocketIDLocked(oldLn)
			oldIno := rs.socketIno
			Expect(rs.socketOwner).To(Equal(socketOwnerKnown))

			pathIno, err := pathInode(sockPath)
			Expect(err).NotTo(HaveOccurred())
			// sockfs ino from the listener differs from the filesystem path ino.
			Expect(oldIno).NotTo(Equal(pathIno))

			Expect(os.Remove(sockPath)).To(Succeed())
			newLn, err := net.Listen("unix", sockPath)
			Expect(err).NotTo(HaveOccurred())
			defer newLn.Close()

			// Ownership still names the original listener inode after path rebind.
			Expect(rs.socketIno).To(Equal(oldIno))

			_ = oldLn.Close()
		})
	})

	DescribeTable("allocating",
		func(req *pluginapi.AllocateRequest, expectedRespLength int, shouldFail bool) {
			conf := &types.UserConfig{ResourceName: "fakename", ResourcePrefix: "rdma", RdmaHcaMax: 100}
			rs, err := newResourceServer(conf, fakeDeviceList, "/var/lib/kubelet", true, false, "", "")
			Expect(err).ToNot(HaveOccurred())

			resp, err := rs.Allocate(context.TODO(), req)

			Expect(len(resp.GetContainerResponses())).To(Equal(expectedRespLength))

			if shouldFail {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
		},
		Entry("allocating successfully 1 deviceID",
			&pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"00:00.01"}}},
			},
			1,
			false,
		),
		PEntry("allocating deviceID that does not exist",
			&pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"00:00.02"}}},
			},
			0,
			true,
		),
		Entry("empty AllocateRequest", &pluginapi.AllocateRequest{}, 0, false),
	)
})

func pathInode(p string) (uint64, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("unsupported stat type %T", fi.Sys())
	}
	return st.Ino, nil
}

// stopHookServerPort is a real resourcesServerPort whose Stop first runs
// onStop, so a test can act at the boundary between the outgoing instance's
// ownership check and its pathname unlink.
type stopHookServerPort struct {
	*resourcesServerPort
	onStop func()
}

func (p *stopHookServerPort) Stop() {
	if p.onStop != nil {
		p.onStop()
	}
	p.resourcesServerPort.Stop()
}
