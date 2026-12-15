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
	"bufio"
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"time"

	"context"

	grpc "google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
	registerapi "k8s.io/kubelet/pkg/apis/pluginregistration/v1"

	"github.com/Mellanox/k8s-rdma-shared-dev-plugin/pkg/cdi"
	"github.com/Mellanox/k8s-rdma-shared-dev-plugin/pkg/types"
)

const (
	// Local use
	watchWaitTime     = 5 * time.Second
	cdiResourcePrefix = "nvidia.com"
	cdiResourceKind   = "net-rdma"
)

// Socket ownership for registration path cleanup (issue #319).
const (
	// socketOwnerNone: no post-Listen ownership; Start reclaim force-removes.
	socketOwnerNone uint8 = iota
	// socketOwnerKnown: sockfs ino captured from the open listener.
	socketOwnerKnown
	// socketOwnerUnknown: Listen succeeded but capture failed; Stop must not remove.
	socketOwnerUnknown
)

type resourcesServerPort struct {
	server *grpc.Server
}

type resourceServer struct {
	pluginapi.UnimplementedDevicePluginServer
	registerapi.UnimplementedRegistrationServer
	activeSockDir     string
	deprecatedSockDir string
	resourceName      string
	watchMode         bool
	socketName        string
	socketPath        string
	// socketOwner/socketIno identify the Listen-created socket so Stop only
	// unlinks the pathname when it still refers to this process's socket.
	// socketIno is the sockfs inode from the open listener (SyscallConn+Fstat),
	// not Lstat on the shared path. See socketOwner* constants.
	socketOwner    uint8
	socketIno      uint64
	socketFileInfo os.FileInfo
	stopWatcher    chan bool
	updateResource chan bool
	health         chan *pluginapi.Device
	rsConnector    types.ResourceServerPort
	rdmaHcaMax     int
	// mutex protects devs, deviceSpec and pciDevices.
	mutex sync.RWMutex
	// lifecycleMu serializes Start/Stop/Restart and socket ownership cleanup
	lifecycleMu      sync.Mutex
	stopping         bool
	generation       uint64
	devs             []*pluginapi.Device
	deviceSpec       []*pluginapi.DeviceSpec
	pciDevices       []types.PciNetDevice
	deviceAllowlist  []*regexp.Regexp
	useCdi           bool
	cdi              cdi.CDI
	cdiResourceName  string
	cdiSpecName      string
	cdiDeviceAliases []cdi.DeviceAlias
}

func (rsc *resourcesServerPort) GetServer() *grpc.Server {
	return rsc.server
}

func (rsc *resourcesServerPort) CreateServer() {
	rsc.server = grpc.NewServer([]grpc.ServerOption{}...)
}

func (rsc *resourcesServerPort) DeleteServer() {
	rsc.server = nil
}

func (rsc *resourcesServerPort) Listen(socketType, socketPath string) (net.Listener, error) {
	return net.Listen(socketType, socketPath)
}

func (rsc *resourcesServerPort) Serve(socket net.Listener) {
	go func() {
		_ = rsc.server.Serve(socket)
	}()
}

func (rsc *resourcesServerPort) Stop() {
	rsc.server.Stop()
}

func (rsc *resourcesServerPort) Close(clientConnection *grpc.ClientConn) {
	_ = clientConnection.Close()
}

func (rsc *resourcesServerPort) Register(client pluginapi.RegistrationClient, reqt *pluginapi.RegisterRequest) error {
	_, err := client.Register(context.Background(), reqt)
	return err
}

func (rsc *resourcesServerPort) GetClientConn(unixSocketPath string) (*grpc.ClientConn, error) {
	var c *grpc.ClientConn
	var err error

	c, err = grpc.NewClient(
		"unix://"+unixSocketPath, grpc.WithTransportCredentials(insecure.NewCredentials()))

	if err != nil {
		return nil, fmt.Errorf("failed to create grpc client connection for %s, %w", unixSocketPath, err)
	}

	return c, nil
}

// resourcePoolID is independent of the other configured pools. The hyphen keeps
// this namespace separate from legacy pool names, which only allow [a-zA-Z0-9_].
func resourcePoolID(resourceName string) string {
	digest := sha256.Sum256([]byte(resourceName))
	return "pool-" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:])
}

func resourceNameCounts(configs []*types.UserConfig) map[string]int {
	nameCounts := make(map[string]int)
	for _, config := range configs {
		nameCounts[config.ResourceName]++
	}
	return nameCounts
}

// resourceSocketNames preserves existing endpoints where possible.
func resourceSocketNames(configs []*types.UserConfig, socketDir string) (map[string]string, error) {
	// Linux sockaddr_un includes a terminating NUL in its 108-byte path field.
	const maxSocketPath = 107
	nameCounts := resourceNameCounts(configs)
	names := make(map[string]string)
	used := make(map[string]string)
	for _, config := range configs {
		resourceName := config.ResourcePrefix + "/" + config.ResourceName
		name := config.ResourceName + "." + socketSuffix
		if nameCounts[config.ResourceName] == 1 && len(filepath.Join(socketDir, name)) <= maxSocketPath {
			names[resourceName] = name
			used[name] = resourceName
		}
	}
	for _, config := range configs {
		resourceName := config.ResourcePrefix + "/" + config.ResourceName
		if _, exists := names[resourceName]; exists {
			continue
		}
		poolID := resourcePoolID(resourceName)
		// Shorten only the temporary endpoint, never the persistent pool ID.
		budget := maxSocketPath - len(filepath.Join(socketDir, "."+socketSuffix))
		if budget <= len("pool-") {
			return nil, fmt.Errorf("socket directory %q is too long for resource %q", socketDir, resourceName)
		}
		if budget < len(poolID) {
			poolID = poolID[:budget]
		}
		name := poolID + "." + socketSuffix
		if other, exists := used[name]; exists {
			return nil, fmt.Errorf("socket name collision between %q and %q in %q", other, resourceName, socketDir)
		}
		names[resourceName] = name
		used[name] = resourceName
	}
	return names, nil
}

// newResourceServer returns an initialized server
func newResourceServer(
	config *types.UserConfig, devices []types.PciNetDevice, kubeletRootDir string, watcherMode, useCdi bool,
	socketName, cdiSpecName string,
) (*resourceServer, error) {
	var devs []*pluginapi.Device

	activeSockDir := getActiveSockDir(kubeletRootDir)
	deprecatedSockDir := getDeprecatedSockDir()
	sockDir := activeSockDir

	if watcherMode {
		log.Printf("Using watch mode with socket directory: %s\n", activeSockDir)
	} else {
		sockDir = deprecatedSockDir
		log.Printf("Using deprecated mode with socket directory: %s\n", deprecatedSockDir)
	}

	if config.RdmaHcaMax < 0 {
		return nil, fmt.Errorf("error: Invalid value for rdmaHcaMax < 0: %d", config.RdmaHcaMax)
	}
	if config.ResourcePrefix == "" {
		return nil, fmt.Errorf("error: Empty resourcePrefix")
	}

	deviceAllowlist, err := compileRdmaDeviceAllowlist(config.RdmaDeviceAllowlist)
	if err != nil {
		return nil, err
	}
	allocationDevices := filterRdmaDevicesForAllocation(devices, deviceAllowlist)
	deviceSpec := getDevicesSpec(allocationDevices)

	if len(deviceSpec) > 0 {
		for n := 0; n < config.RdmaHcaMax; n++ {
			id := n
			dpDevice := &pluginapi.Device{
				ID:     strconv.Itoa(id),
				Health: pluginapi.Healthy,
			}
			devs = append(devs, dpDevice)
		}
	} else {
		log.Printf("Warning: no Rdma Devices were found for resource %s\n", config.ResourceName)
	}

	if socketName == "" {
		socketName = config.ResourceName + "." + socketSuffix
	}
	if cdiSpecName == "" {
		cdiSpecName = config.ResourceName
	}

	return &resourceServer{
		activeSockDir:     activeSockDir,
		deprecatedSockDir: deprecatedSockDir,
		resourceName:      fmt.Sprintf("%s/%s", config.ResourcePrefix, config.ResourceName),
		socketName:        socketName,
		socketPath:        filepath.Join(sockDir, socketName),
		watchMode:         watcherMode,
		devs:              devs,
		deviceSpec:        deviceSpec,
		stopWatcher:       make(chan bool),
		updateResource:    make(chan bool, 1),
		health:            make(chan *pluginapi.Device),
		rsConnector:       &resourcesServerPort{},
		rdmaHcaMax:        config.RdmaHcaMax,
		pciDevices:        allocationDevices,
		deviceAllowlist:   deviceAllowlist,
		useCdi:            useCdi,
		cdi:               cdi.New(),
		cdiResourceName:   resourcePoolID(config.ResourcePrefix + "/" + config.ResourceName),
		cdiSpecName:       cdiSpecName,
	}, nil
}

func detectPluginWatchMode(sockDir string) bool {
	if _, err := os.Stat(sockDir); err != nil {
		return false
	}
	return true
}

// Start starts the gRPC server of the device plugin
func (rs *resourceServer) Start() error {
	rs.lifecycleMu.Lock()
	defer rs.lifecycleMu.Unlock()
	return rs.startLocked()
}

func (rs *resourceServer) startLocked() error {
	return rs.startWithPathLockLocked(lockSocketPath(rs.socketPath))
}

// Caller holds lifecycleMu and the path lock; release the latter after binding.
func (rs *resourceServer) startWithPathLockLocked(unlock func()) error {
	rs.stopping = false
	rs.generation++
	// Reclaim, bind and identity capture run under the cross-process path
	// lock so an outgoing instance cannot pass its ownership check and then
	// unlink the socket bound here (see lockSocketPath).
	// Pre-listen reclaim: clear ownership so cleanup force-removes any stale sock.
	rs.clearSocketOwnershipLocked()
	_ = rs.cleanupLocked()
	log.Printf("starting %s device plugin endpoint at: %s\n", rs.resourceName, rs.socketName)
	rs.rsConnector.CreateServer()
	sock, err := rs.rsConnector.Listen("unix", rs.socketPath)
	if err != nil {
		unlock()
		return err
	}
	rs.recordSocketIDLocked(sock)
	rs.socketFileInfo, _ = os.Lstat(rs.socketPath)
	unlock()

	if rs.watchMode {
		registerapi.RegisterRegistrationServer(rs.rsConnector.GetServer(), rs)
	}
	pluginapi.RegisterDevicePluginServer(rs.rsConnector.GetServer(), &resourceServerInstance{rs, rs.generation})

	rs.rsConnector.Serve(sock)

	// Get client connection
	conn, err := rs.rsConnector.GetClientConn(rs.socketPath)
	if err != nil {
		return err
	}
	rs.rsConnector.Close(conn)

	log.Printf("%s device plugin endpoint started serving", rs.resourceName)

	if !rs.watchMode {
		if err = rs.register(); err != nil {
			_ = rs.stopAndRemoveOwnedSocketLocked()
			return err
		}
	}

	return nil
}

// Stop stops the gRPC server
//
// In non-watch mode the watcher is signaled before lifecycleMu is taken:
// Watch calls Restart, which takes lifecycleMu, so sending on the unbuffered
// stopWatcher while holding the lock could deadlock against a Watch that has
// just decided to restart.
func (rs *resourceServer) Stop() error {
	rs.lifecycleMu.Lock()
	// Invalidate queued recovery before waiting for the legacy watcher.
	rs.stopping = true
	rs.generation++
	running := rs.rsConnector != nil && rs.rsConnector.GetServer() != nil
	rs.lifecycleMu.Unlock()
	if !running {
		return nil
	}

	if !rs.watchMode {
		rs.stopWatcher <- true
	}

	rs.lifecycleMu.Lock()
	defer rs.lifecycleMu.Unlock()
	return rs.stopLocked()
}

func (rs *resourceServer) stopLocked() error {
	log.Printf("stopping %s device plugin server...", rs.resourceName)
	if rs.rsConnector == nil || rs.rsConnector.GetServer() == nil {
		return nil
	}

	err := rs.stopAndRemoveOwnedSocketLocked()
	rs.rsConnector.DeleteServer()
	return err
}

// stopAndRemoveOwnedSocketLocked stops the grpc server and unlinks socketPath
// only if it still refers to this server's socket.
//
// The ownership check, the listener close and the unlink all run under the
// cross-process path lock. A replacement instance takes the same lock around
// its reclaim and bind in startLocked, so it cannot bind the path between our
// check and our os.Remove; lifecycleMu alone only serializes this instance.
// Caller must hold lifecycleMu.
func (rs *resourceServer) stopAndRemoveOwnedSocketLocked() error {
	unlock := lockSocketPath(rs.socketPath)
	defer unlock()

	// Decide path removal while the listen socket is still alive so sockfs
	// ownership can be checked via /proc/net/unix. grpc Stop closes the listener.
	removePath := rs.shouldRemoveSocketPathLocked()
	rs.clearSocketOwnershipLocked()

	// Note: stopping RPC server will cancel any outstanding ListAndWatch() calls
	rs.rsConnector.Stop()

	if removePath {
		if err := os.Remove(rs.socketPath); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// lockSocketPath takes an exclusive flock(2) on the directory holding
// socketPath and returns the matching unlock func.
//
// Ownership checks on the pathname are check-then-act: another plugin process
// (for example the replacement pod during a DaemonSet rolling update) can bind
// the path after our check and before our unlink. Every instance takes this
// lock around "check + unlink" and around "reclaim + bind", which makes the two
// sequences mutually exclusive across processes. The directory itself is
// locked instead of a sidecar lock file because kubelet clears the
// device-plugins directory on restart, which would silently swap a lock
// file's inode under a holder. flock is per open file description, so
// separate resource servers in one process also exclude each other; the
// critical sections are short and never nest.
//
// If the lock cannot be taken the caller proceeds unlocked (the previous
// behavior) after logging a warning.
func lockSocketPath(socketPath string) func() {
	dir := filepath.Dir(socketPath)
	f, err := os.Open(dir)
	if err != nil {
		log.Printf("warning: cannot open %s to lock socket path %s: %v", dir, socketPath, err)
		return func() {}
	}
	//nolint:gosec // fd comes from the runtime and always fits in int
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		log.Printf("warning: cannot lock %s for socket path %s: %v", dir, socketPath, err)
		_ = f.Close()
		return func() {}
	}
	return func() {
		//nolint:gosec // fd comes from the runtime and always fits in int
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
}

// Restart restart plugin server
func (rs *resourceServer) Restart() error {
	rs.lifecycleMu.Lock()
	defer rs.lifecycleMu.Unlock()
	return rs.restartLocked()
}

func (rs *resourceServer) restartLocked() error {
	if rs.stopping {
		return nil
	}

	log.Printf("restarting %s device plugin server...", rs.resourceName)
	if rs.rsConnector == nil || rs.rsConnector.GetServer() == nil {
		return fmt.Errorf("grpc server instance not found for %s", rs.resourceName)
	}

	rs.rsConnector.Stop()
	rs.rsConnector.DeleteServer()

	return rs.startLocked()
}

// restartIfCurrent serializes recovery with shutdown and ignores callbacks from
// replaced instances, including cancellation caused by an intentional Restart.
func (rs *resourceServer) restartIfCurrent(generation uint64) error {
	rs.lifecycleMu.Lock()
	defer rs.lifecycleMu.Unlock()
	if rs.stopping || generation != rs.generation {
		return nil
	}
	// Keep ownership validation and rebind in one cross-process critical section.
	unlock := lockSocketPath(rs.socketPath)
	if !rs.canRecoverSocketLocked() {
		unlock()
		log.Printf("skipping recovery of %s: socket ownership changed or cannot be verified", rs.resourceName)
		return nil
	}
	if rs.rsConnector == nil || rs.rsConnector.GetServer() == nil {
		unlock()
		return nil
	}
	rs.rsConnector.Stop()
	rs.rsConnector.DeleteServer()
	return rs.startWithPathLockLocked(unlock)
}

// Caller holds lifecycleMu and the path lock. Inspect listeners only: accepted
// connections also carry the path in /proc/net/unix but do not own the binding.
func (rs *resourceServer) canRecoverSocketLocked() bool {
	info, err := os.Lstat(rs.socketPath)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil || rs.socketFileInfo == nil || !os.SameFile(info, rs.socketFileInfo) {
		return false
	}
	inos, err := unixSocketInodesForPathFiltered(rs.socketPath, true)
	if err != nil {
		return false
	}
	// SameFile identifies the current binding. Older, unlinked listeners may
	// still appear under the same path until their owning instances stop.
	for _, ino := range inos {
		if ino == rs.socketIno {
			return true
		}
	}
	return false
}

// Watch for Kubelet socket file; if not present restart server
func (rs *resourceServer) Watch() {
	// Watch for Kubelet socket file; if not present restart server
	for {
		select {
		case stop := <-rs.stopWatcher:
			if stop {
				log.Printf("kubelet watcher stopped for server %s", rs.socketPath)
				return
			}
		default:
			_, err := os.Lstat(rs.socketPath)
			if err != nil {
				// Socket file not found; restart server
				log.Printf("warning: server endpoint not found %s", rs.socketName)
				log.Printf("warning: most likely Kubelet restarted")
				if err := rs.Restart(); err != nil {
					log.Printf("error: unable to restart server %v", err)
				}
			}
		}
		// Sleep for some intervals; TODO: investigate on suggested interval
		time.Sleep(watchWaitTime)
	}
}

// Register registers the device plugin for the given resourceName with Kubelet.
func (rs *resourceServer) register() error {
	kubeletEndpoint := filepath.Join(rs.deprecatedSockDir, kubeEndPoint)
	conn, err := rs.rsConnector.GetClientConn(kubeletEndpoint)
	if err != nil {
		return err
	}
	defer rs.rsConnector.Close(conn)

	client := pluginapi.NewRegistrationClient(conn)
	reqt := &pluginapi.RegisterRequest{
		Version:      pluginapi.Version,
		Endpoint:     rs.socketName,
		ResourceName: rs.resourceName,
	}

	return rs.rsConnector.Register(client, reqt)
}

// ListAndWatch lists devices and update that list according to the health status
func (rs *resourceServer) ListAndWatch(e *pluginapi.Empty, s pluginapi.DevicePlugin_ListAndWatchServer) error {
	rs.lifecycleMu.Lock()
	instance := &resourceServerInstance{rs, rs.generation}
	rs.lifecycleMu.Unlock()
	return instance.ListAndWatch(e, s)
}

// Bind each handler to its serving instance: even a delayed RPC on an old
// server must not restart its replacement. All other RPCs use resourceServer.
type resourceServerInstance struct {
	*resourceServer
	generation uint64
}

func (instance *resourceServerInstance) recoverStream() {
	go func() {
		if err := instance.restartIfCurrent(instance.generation); err != nil {
			log.Printf("unable to restart %s after ListAndWatch closed: %v", instance.resourceName, err)
		}
	}()
}

func (instance *resourceServerInstance) ListAndWatch(_ *pluginapi.Empty,
	s pluginapi.DevicePlugin_ListAndWatchServer) error {
	rs := instance.resourceServer
	log.Printf("ListAndWatch called by kubelet for: %s", rs.resourceName)
	resp := new(pluginapi.ListAndWatchResponse)

	// A CDI allocation must never reference identities that have not been
	// written yet, so make the initial spec durable before advertising devices.
	if err := rs.updateCDISpec(); err != nil {
		log.Printf("cannot update CDI specs: %v", err)
		instance.recoverStream()
		return err
	}

	// Send initial list of devices
	if err := rs.sendDevices(resp, s); err != nil {
		instance.recoverStream()
		return err
	}

	for {
		select {
		case <-s.Context().Done():
			log.Printf("ListAndWatch stream close: %v", s.Context().Err())
			// Stop asynchronously rather than stopping this RPC's server inline.
			instance.recoverStream()
			return nil
		case d := <-rs.health:
			// FIXME: there is no way to recover from the Unhealthy state.
			d.Health = pluginapi.Unhealthy
			if err := s.Send(&pluginapi.ListAndWatchResponse{Devices: rs.devs}); err != nil {
				instance.recoverStream()
				return err
			}
		case <-rs.updateResource:
			if err := rs.sendDevices(resp, s); err != nil {
				// The old stream may not be closed properly, return to close it
				// and pass the update event to the new stream for processing
				rs.notifyUpdate()
				instance.recoverStream()
				return err
			}
		}
	}
}

func (rs *resourceServer) updateCDISpec() error {
	// check if CDI mode is enabled
	if !rs.useCdi {
		return nil
	}

	rs.mutex.Lock()
	defer rs.mutex.Unlock()

	pciDevices := append([]types.PciNetDevice(nil), rs.pciDevices...)
	return rs.writeCDISpec(pciDevices)
}

func (rs *resourceServer) writeCDISpec(pciDevices []types.PciNetDevice) error {
	if !rs.useCdi {
		return nil
	}

	err := rs.cdi.CreateCDISpec(
		cdiResourcePrefix, cdiResourceKind, rs.cdiSpecName, pciDevices, rs.cdiDeviceAliases)
	if err != nil {
		log.Printf("updateCDISpec(): error creating CDI spec: %v", err)
		return err
	}
	return nil
}

func (rs *resourceServer) sendDevices(resp *pluginapi.ListAndWatchResponse,
	s pluginapi.DevicePlugin_ListAndWatchServer) error {
	rs.mutex.RLock()
	defer rs.mutex.RUnlock()
	log.Printf("Updating \"%s\" devices", rs.resourceName)
	resp.Devices = rs.devs

	if err := s.Send(resp); err != nil {
		log.Printf("error: failed to update \"%s\" resouces: %v", rs.resourceName, err)
		return err
	}
	log.Printf("exposing \"%d\" devices", len(rs.devs))
	return nil
}

// Allocate which return list of devices.
func (rs *resourceServer) Allocate(_ context.Context, r *pluginapi.AllocateRequest) (
	*pluginapi.AllocateResponse, error) {
	log.Println("allocate request:", r)

	rs.mutex.RLock()
	defer rs.mutex.RUnlock()
	ress := make([]*pluginapi.ContainerAllocateResponse, len(r.GetContainerRequests()))

	for i := range r.GetContainerRequests() {
		ress[i] = &pluginapi.ContainerAllocateResponse{}

		if rs.useCdi {
			var err error
			ress[i].Annotations, err = rs.cdi.CreateContainerAnnotations(
				rs.pciDevices, cdiResourcePrefix, cdiResourceKind, rs.cdiSpecName, rs.cdiResourceName)
			if err != nil {
				return nil, fmt.Errorf("cant create container annotation: %s", err)
			}
		} else {
			ress[i].Devices = rs.deviceSpec
		}
	}

	response := pluginapi.AllocateResponse{
		ContainerResponses: ress,
	}

	log.Println("allocate response: ", &response)
	return &response, nil
}

// GetDevicePluginOptions returns options to be communicated with Device Manager
func (rs *resourceServer) GetDevicePluginOptions(context.Context, *pluginapi.Empty) (
	*pluginapi.DevicePluginOptions, error) {
	return &pluginapi.DevicePluginOptions{
		PreStartRequired: false,
	}, nil
}

// PreStartContainer is called, if indicated by Device Plugin during registeration phase
func (rs *resourceServer) PreStartContainer(context.Context, *pluginapi.PreStartContainerRequest) (
	*pluginapi.PreStartContainerResponse, error) {
	return &pluginapi.PreStartContainerResponse{}, nil
}

// recordSocketIDLocked captures the sockfs inode from the open listener returned
// by Listen (UnixListener.SyscallConn + Fstat), not from Lstat on the shared
// pathname, so a racing replacement cannot make us record the wrong identity.
// SyscallConn is used instead of File(): File() can put the listen socket into
// blocking mode and break grpc Serve/Stop.
// Caller must hold lifecycleMu.
func (rs *resourceServer) recordSocketIDLocked(listener net.Listener) {
	rs.clearSocketOwnershipLocked()

	ul, ok := listener.(*net.UnixListener)
	if !ok {
		log.Printf("warning: failed to record socket identity for %s: listener is %T", rs.socketPath, listener)
		rs.socketOwner = socketOwnerUnknown
		return
	}
	// net.Listen("unix", ...) listeners unlink their path on Close by
	// default, and grpc Stop closes the listener. Path removal is owned by
	// shouldRemoveSocketPathLocked, so the close must not unlink the path a
	// replacement instance may have bound in the meantime.
	ul.SetUnlinkOnClose(false)
	sc, err := ul.SyscallConn()
	if err != nil {
		log.Printf("warning: failed to record socket identity for %s: %v", rs.socketPath, err)
		rs.socketOwner = socketOwnerUnknown
		return
	}
	var st syscall.Stat_t
	var ferr error
	err = sc.Control(func(fd uintptr) {
		ferr = syscall.Fstat(int(fd), &st) //nolint:gosec // fd comes from the runtime and always fits in int
	})
	if err != nil || ferr != nil {
		if err == nil {
			err = ferr
		}
		log.Printf("warning: failed to record socket identity for %s: %v", rs.socketPath, err)
		rs.socketOwner = socketOwnerUnknown
		return
	}
	rs.socketOwner = socketOwnerKnown
	rs.socketIno = st.Ino
}

func (rs *resourceServer) clearSocketOwnershipLocked() {
	rs.socketOwner = socketOwnerNone
	rs.socketIno = 0
}

// shouldRemoveSocketPathLocked reports whether Stop/cleanup should unlink socketPath.
// Caller must hold lifecycleMu. For Stop, call before the listen socket is closed.
func (rs *resourceServer) shouldRemoveSocketPathLocked() bool {
	switch rs.socketOwner {
	case socketOwnerUnknown:
		log.Printf("skipping remove of %s: socket ownership unknown after Listen", rs.socketPath)
		return false
	case socketOwnerKnown:
		if _, err := os.Lstat(rs.socketPath); err != nil {
			if os.IsNotExist(err) {
				return false
			}
			log.Printf("warning: skipping remove of %s: %v", rs.socketPath, err)
			return false
		}
		if !socketPathOwnedSolelyBy(rs.socketPath, rs.socketIno) {
			log.Printf("skipping remove of %s: path no longer refers to this server's socket", rs.socketPath)
			return false
		}
		return true
	default: // socketOwnerNone
		return true
	}
}

// Column indexes in /proc/net/unix rows:
// Num RefCount Protocol Flags Type St Inode Path.
const (
	procNetUnixInodeField = 6
	procNetUnixPathField  = 7
)

// unixSocketInodesForPath returns sockfs inodes bound to path in /proc/net/unix.
//
// /proc/net/unix only lists sockets of the reader's network namespace. The
// ownership check is sound because the plugin DaemonSet runs with
// hostNetwork: true, so the outgoing and the replacement pod share the host
// namespace and each sees the other's binding. Without hostNetwork the old pod
// would only see its own entry, treat itself as the sole owner and remove the
// replacement's socket.
// On Linux, Fstat on a Unix listen fd yields a sockfs inode that matches this
// table, not the filesystem inode from Lstat on the pathname.
func unixSocketInodesForPath(socketPath string) ([]uint64, error) {
	return unixSocketInodesForPathFiltered(socketPath, false)
}

func unixSocketInodesForPathFiltered(socketPath string, listenersOnly bool) ([]uint64, error) {
	f, err := os.Open("/proc/net/unix")
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var inos []uint64
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return inos, sc.Err()
	}
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) <= procNetUnixPathField {
			continue
		}
		// SO_ACCEPTCON marks a listening Unix socket.
		if listenersOnly && fields[3] != "00010000" {
			continue
		}
		p := fields[procNetUnixPathField]
		if len(fields) > procNetUnixPathField+1 {
			p = strings.Join(fields[procNetUnixPathField:], " ")
		}
		if p != socketPath {
			continue
		}
		ino, err := strconv.ParseUint(fields[procNetUnixInodeField], 10, 64)
		if err != nil {
			continue
		}
		inos = append(inos, ino)
	}
	return inos, sc.Err()
}

func socketPathOwnedSolelyBy(socketPath string, ino uint64) bool {
	inos, err := unixSocketInodesForPath(socketPath)
	if err != nil {
		log.Printf("warning: cannot verify socket ownership for %s: %v", socketPath, err)
		return false
	}
	return len(inos) == 1 && inos[0] == ino
}

// cleanup removes the registration socket pathname according to ownership.
// Tests call cleanup(); Start uses cleanupLocked under lifecycleMu.
func (rs *resourceServer) cleanup() error {
	rs.lifecycleMu.Lock()
	defer rs.lifecycleMu.Unlock()
	return rs.cleanupLocked()
}

// cleanupLocked removes the registration socket pathname.
// socketOwnerNone: unconditional remove so Start can reclaim a stale sock.
// socketOwnerKnown: remove only if this server is the sole /proc/net/unix binder.
// socketOwnerUnknown: refuse remove (failed post-Listen capture).
// Caller must hold lifecycleMu.
func (rs *resourceServer) cleanupLocked() error {
	if !rs.shouldRemoveSocketPathLocked() {
		rs.clearSocketOwnershipLocked()
		return nil
	}
	if err := os.Remove(rs.socketPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	rs.clearSocketOwnershipLocked()
	return nil
}

// GetInfo get info of plugin
func (rs *resourceServer) GetInfo(_ context.Context, _ *registerapi.InfoRequest) (*registerapi.PluginInfo, error) {
	pluginInfoResponse := &registerapi.PluginInfo{
		Type:              registerapi.DevicePlugin,
		Name:              rs.resourceName,
		Endpoint:          filepath.Join(rs.activeSockDir, rs.socketName),
		SupportedVersions: []string{"v1alpha1", "v1beta1"},
	}
	return pluginInfoResponse, nil
}

// NotifyRegistrationStatus notify for registration status
func (rs *resourceServer) NotifyRegistrationStatus(_ context.Context, regstat *registerapi.RegistrationStatus) (
	*registerapi.RegistrationStatusResponse, error) {
	if regstat.PluginRegistered {
		log.Printf("%s gets registered successfully at Kubelet \n", rs.socketName)
	} else {
		log.Printf("%s failed to be registered at Kubelet: %v; restarting.\n", rs.socketName, regstat.Error)
		rs.rsConnector.Stop()
	}
	return &registerapi.RegistrationStatusResponse{}, nil
}

func (rs *resourceServer) UpdateDevices(devices []types.PciNetDevice) {
	var needUpdate bool

	// Lock reading for plugin server for updating
	rs.mutex.Lock()
	defer func() {
		rs.mutex.Unlock()
		// Notify after unlocking so ListAndWatch can read the updated inventory.
		if needUpdate {
			rs.notifyUpdate()
		}
	}()

	// Device discovery remains unfiltered; only the specs exposed to a
	// container are reduced to the configured allowlist.
	allocationDevices := filterRdmaDevicesForAllocation(devices, rs.deviceAllowlist)
	deviceSpec := getDevicesSpec(allocationDevices)
	deviceSpecChanged := devicesChanged(rs.deviceSpec, deviceSpec)
	cdiSpecChanged := rs.useCdi && pciDevicesChanged(rs.pciDevices, allocationDevices)

	// Publish new CDI identities only after their spec is durable. Allocate
	// holds the same mutex, so it can observe either the complete old state or
	// the complete new state, never annotations for a missing CDI device.
	if cdiSpecChanged {
		if err := rs.writeCDISpec(allocationDevices); err != nil {
			log.Printf("cannot update CDI specs for %q: %v", rs.resourceName, err)
			return
		}
	}
	rs.pciDevices = allocationDevices

	if !deviceSpecChanged && !cdiSpecChanged {
		log.Printf("no changes to devices for \"%s\"", rs.resourceName)
		log.Printf("exposing \"%d\" devices", len(rs.devs))
		return
	}

	needUpdate = true
	if !deviceSpecChanged {
		return
	}

	rs.deviceSpec = deviceSpec

	// In case no RDMA resource report 0 resources
	if len(rs.deviceSpec) == 0 {
		rs.devs = []*pluginapi.Device{}
		return
	}

	// Create devices list if not exists
	if len(rs.devs) == 0 {
		var devs []*pluginapi.Device
		for n := 0; n < rs.rdmaHcaMax; n++ {
			id := n
			dpDevice := &pluginapi.Device{
				ID:     strconv.Itoa(id),
				Health: pluginapi.Healthy,
			}
			devs = append(devs, dpDevice)
		}
		rs.devs = devs
	}
}

func (rs *resourceServer) notifyUpdate() {
	// ListAndWatch sends the current inventory, so one pending notification is
	// sufficient. Do not block discovery while the stream is disconnected.
	select {
	case rs.updateResource <- true:
	default:
	}
}

func (rs *resourceServer) GetPreferredAllocation(
	_ context.Context, _ *pluginapi.PreferredAllocationRequest) (*pluginapi.PreferredAllocationResponse, error) {
	return nil, nil
}

// devicesChanged detect if original and new devices are different
func devicesChanged(deviceList, newDeviceList []*pluginapi.DeviceSpec) bool {
	if len(deviceList) != len(newDeviceList) {
		return true
	}

	deviceListMap := map[string]bool{}
	for _, dev := range deviceList {
		deviceListMap[dev.HostPath] = true
	}

	for _, dev := range newDeviceList {
		if _, exists := deviceListMap[dev.HostPath]; !exists {
			return true
		}
	}

	return false
}

// pciDevicesChanged detects changes to the CDI device identity or to the
// grouping of character devices under each PCI function.
func pciDevicesChanged(deviceList, newDeviceList []types.PciNetDevice) bool {
	if len(deviceList) != len(newDeviceList) {
		return true
	}

	for index := range deviceList {
		if deviceList[index].GetPciAddr() != newDeviceList[index].GetPciAddr() ||
			devicesChanged(deviceList[index].GetRdmaSpec(), newDeviceList[index].GetRdmaSpec()) {
			return true
		}
	}

	return false
}

// getDevicesSpec return devicesSpec for given NetDevs
func getDevicesSpec(devices []types.PciNetDevice) []*pluginapi.DeviceSpec {
	devicesSpec := make([]*pluginapi.DeviceSpec, 0)
	for _, device := range devices {
		rdmaDeviceSpec := device.GetRdmaSpec()
		if len(rdmaDeviceSpec) == 0 {
			log.Printf("Warning: non-Rdma Device %s\n", device.GetPciAddr())
		}
		devicesSpec = append(devicesSpec, rdmaDeviceSpec...)
	}

	return devicesSpec
}
