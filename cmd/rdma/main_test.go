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

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
	"github.com/containernetworking/plugins/pkg/ns"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"

	"github.com/k8snetworkplumbingwg/rdma-cni/pkg/cache"
	cacheMocks "github.com/k8snetworkplumbingwg/rdma-cni/pkg/cache/mocks"
	"github.com/k8snetworkplumbingwg/rdma-cni/pkg/rdma"
	rdmaMocks "github.com/k8snetworkplumbingwg/rdma-cni/pkg/rdma/mocks"
	rdmaTypes "github.com/k8snetworkplumbingwg/rdma-cni/pkg/types"
)

func generateNetConfCmdDel(netName string, qos rdmaTypes.RDMAQoS) rdmaTypes.RdmaNetConf {
	return rdmaTypes.RdmaNetConf{
		NetConf: types.NetConf{
			CNIVersion:    "0.4.0",
			Name:          netName,
			Type:          "rdma",
			Capabilities:  nil,
			IPAM:          types.IPAM{},
			DNS:           types.DNS{},
			RawPrevResult: nil,
			PrevResult:    nil,
		},
		DeviceID: "",
		RDMAQoS:  qos,
	}
}

func generateNetConfCmdAdd(netName, cIfname, deviceID string, rdmaDevName string, qos rdmaTypes.RDMAQoS) rdmaTypes.RdmaNetConf {
	prevResult := current.Result{
		CNIVersion: "0.4.0",
		Interfaces: []*current.Interface{{
			Name:    cIfname,
			Mac:     "42:86:24:84:4f:b1",
			Sandbox: "/proc/1/ns/net",
		}},
		IPs:    nil,
		Routes: nil,
		DNS:    types.DNS{},
	}
	bytes, _ := json.Marshal(prevResult)
	var raw map[string]interface{}
	_ = json.Unmarshal(bytes, &raw)

	return rdmaTypes.RdmaNetConf{
		NetConf: types.NetConf{
			CNIVersion:    "0.4.0",
			Name:          netName,
			Type:          "rdma",
			Capabilities:  nil,
			IPAM:          types.IPAM{},
			DNS:           types.DNS{},
			RawPrevResult: raw,
			PrevResult:    nil,
		},
		DeviceID: deviceID,
		RDMAQoS:  qos,
		Args:     rdmaTypes.CNIArgs{CNI: rdmaTypes.RdmaCNIArgs{RDMADeviceName: rdmaDevName}},
	}
}

func generateArgs(nsPath, cid, cIfname string, netconf *rdmaTypes.RdmaNetConf) skel.CmdArgs {
	bytes, _ := json.Marshal(*netconf)
	return skel.CmdArgs{
		ContainerID: cid,
		Netns:       nsPath,
		IfName:      cIfname,
		Args:        "",
		Path:        "",
		StdinData:   bytes,
	}
}

func generateRdmaNetState(deviceID, sanboxRdmaDev, containerRdmaDev string, qos rdmaTypes.RDMAQoS) rdmaTypes.RdmaNetState {
	state := rdmaTypes.NewRdmaNetState()
	state.DeviceID = deviceID
	state.SandboxRdmaDevName = sanboxRdmaDev
	state.ContainerRdmaDevName = containerRdmaDev
	state.RDMAQoS = qos
	return state
}

type dummyNetNs struct {
	fd   uintptr
	path string
}

func (dns *dummyNetNs) Fd() uintptr {
	return dns.fd
}

func (dns *dummyNetNs) Do(toRun func(ns.NetNS) error) error {
	return toRun(&dummyNetNs{fd: 19, path: "dummy/path"})
}

func (dns *dummyNetNs) Set() error {
	return nil
}

func (dns *dummyNetNs) Path() string {
	return dns.path
}

func (dns *dummyNetNs) Close() error {
	return nil
}

type dummyNsMananger struct {
}

func (nsm *dummyNsMananger) GetNS(nspath string) (ns.NetNS, error) {
	return &dummyNetNs{path: nspath, fd: 17}, nil
}

func (nsm *dummyNsMananger) GetCurrentNS() (ns.NetNS, error) {
	return &dummyNetNs{path: "/proc/2/ns/net", fd: 17}, nil
}

var _ = Describe("Main", func() {
	var (
		plugin             rdmaCniPlugin
		dummyNsMgr         dummyNsMananger
		rdmaMgrMock        rdmaMocks.MockManager
		rdmaQoSManagerMock rdmaMocks.MockQoSManager
		stateCacheMock     cacheMocks.MockStateCache
		t                  GinkgoTInterface
	)

	JustBeforeEach(func() {
		rdmaMgrMock = rdmaMocks.MockManager{}
		dummyNsMgr = dummyNsMananger{}
		stateCacheMock = cacheMocks.MockStateCache{}
		t = GinkgoT()
		plugin = rdmaCniPlugin{
			rdmaManager: &rdmaMgrMock,
			qosManager:  &rdmaQoSManagerMock,
			stateCache:  &stateCacheMock,
			nsManager:   &dummyNsMgr,
		}
	})

	Describe("Test ensureRdmaSystemMode()", func() {

		Context("Bad flows", func() {
			It("Should error out if rdma system namespace mode is not exclusive", func() {
				rdmaMgrMock.On("GetSystemRdmaMode").Return(rdma.RdmaSysModeShared, nil)
				err := plugin.ensureRdmaSystemMode()
				Expect(err).To(HaveOccurred())
				rdmaMgrMock.AssertExpectations(t)
			})
			It("Should error out on failure to get rdma system namespace mode", func() {
				retErr := fmt.Errorf("error")
				rdmaMgrMock.On("GetSystemRdmaMode").Return("", retErr)
				err := plugin.ensureRdmaSystemMode()
				Expect(err).To(HaveOccurred())
				rdmaMgrMock.AssertExpectations(t)
			})
		})
		Context("Good flow", func() {
			It("Should succeed if rdma system namespace mode is exclusive", func() {
				rdmaMgrMock.On("GetSystemRdmaMode").Return(rdma.RdmaSysModeExclusive, nil)
				Expect(plugin.ensureRdmaSystemMode()).To(Succeed())
				rdmaMgrMock.AssertExpectations(t)
			})
		})
	})

	Describe("Test moveRdmaDevToNs()", func() {

		Context("Good flow", func() {
			It("Should succeed and move RDMA device to given namespace", func() {
				rdmaDev := "mlx5_5"
				nsPath := "/proc/666/ns/net"
				containerNs, _ := dummyNsMgr.GetNS(nsPath)
				rdmaMgrMock.On("MoveRdmaDevToNs", rdmaDev, containerNs).Return(nil)
				Expect(plugin.moveRdmaDevToNs(rdmaDev, nsPath)).To(Succeed())
				rdmaMgrMock.AssertExpectations(t)
			})
		})
		Context("Bad flow", func() {
			It("Should fail", func() {
				retErr := fmt.Errorf("error occurred")
				rdmaMgrMock.On(
					"MoveRdmaDevToNs",
					mock.AnythingOfType("string"),
					mock.AnythingOfType("*main.dummyNetNs")).Return(retErr)
				err := plugin.moveRdmaDevToNs("mlx5_5", "/proc/666/ns/net")
				Expect(err).To(HaveOccurred())
				rdmaMgrMock.AssertExpectations(t)
			})
		})
	})

	Describe("Test moveRdmaDevFromNs()", func() {

		Context("Good flow", func() {
			It("Should succeed and move RDMA device to current namespace", func() {
				rdmaDev := "mlx5_5"
				nsPath := "/proc/666/ns/net"
				currNs, _ := dummyNsMgr.GetCurrentNS()
				rdmaMgrMock.On("MoveRdmaDevToNs", rdmaDev, currNs).Return(nil)
				Expect(plugin.moveRdmaDevFromNs(rdmaDev, nsPath)).To(Succeed())
				rdmaMgrMock.AssertExpectations(t)
			})
		})
		Context("Bad flow", func() {
			It("Should fail", func() {
				retErr := fmt.Errorf("error occurred")
				rdmaMgrMock.On("MoveRdmaDevToNs",
					mock.AnythingOfType("string"),
					mock.AnythingOfType("*main.dummyNetNs")).Return(retErr)
				err := plugin.moveRdmaDevFromNs("mlx5_5", "/proc/666/ns/net")
				Expect(err).To(HaveOccurred())
				rdmaMgrMock.AssertExpectations(t)
			})
		})
	})

	Describe("Test CmdAdd()", func() {
		Context("Valid configuration provided", func() {
			It("Should succeed and move Rdma device associated with provided PCI DeviceID to Namespace", func() {
				pciDev := "0000:04:00.5"
				netName := "rdma-net"
				cIfname := "net1"
				rdmaDev := rdmaDevPrefix + cIfname
				origRdmaDev := "mlx5_4"
				cid := "a1b2c3d4e5f6"
				qos := rdmaTypes.RDMAQoS{TOS: 96, TC: 26}
				hostQos := rdmaTypes.RDMAQoS{TOS: 0, TC: 0}
				cnsPath := "/proc/12444/ns/net"
				cns, _ := dummyNsMgr.GetNS(cnsPath)
				netconf := generateNetConfCmdAdd(netName, cIfname, pciDev, "", qos)
				args := generateArgs(cnsPath, cid, cIfname, &netconf)
				rdmaMgrMock.On("GetSystemRdmaMode").Return(rdma.RdmaSysModeExclusive, nil)
				rdmaMgrMock.On("GetRdmaDevsForPciDev", pciDev).Return([]string{origRdmaDev}, nil)
				rdmaMgrMock.On("SetRdmaDevName", origRdmaDev, rdmaDev).Return(nil)
				rdmaMgrMock.On("MoveRdmaDevToNs", rdmaDev, cns).Return(nil)
				rdmaQoSManagerMock.On("LoadRdmaCniQoSConfig", qos).Return(nil)
				rdmaQoSManagerMock.On("GetRdmaDevQoS", origRdmaDev).Return(hostQos, qos, nil)
				rdmaQoSManagerMock.On("SetRdmaDevQoS", nil, origRdmaDev, rdmaTypes.RDMAQoS{TOS: 0, TC: qos.TC}).Return(nil)
				rdmaQoSManagerMock.On("SetRdmaDevQoS", cns, rdmaDev, rdmaTypes.RDMAQoS{TOS: qos.TOS, TC: 0}).Return(nil)
				stateCacheMock.On("GetStateRef", netName, cid, cIfname).Return(cache.StateRef("some-ref"))
				expectedState := generateRdmaNetState(pciDev, origRdmaDev, rdmaDev, hostQos)
				stateCacheMock.On("Save", mock.AnythingOfType("cache.StateRef"), &expectedState).Return(nil)
				err := plugin.CmdAdd(&args)
				Expect(err).ToNot(HaveOccurred())
				rdmaMgrMock.AssertExpectations(t)
				stateCacheMock.AssertExpectations(t)
			})
			It("Should succeed and move Rdma device associated with auxiliary device DeviceID to Namespace", func() {
				auxDev := "mlx5_core.sf.6"
				netName := "rdma-net"
				cIfname := "net2"
				rdmaDev := rdmaDevPrefix + cIfname
				origRdmaDev := "mlx5_6"
				cid := "a6b5c4d3e2f1"
				qos := rdmaTypes.RDMAQoS{TOS: 102, TC: 10}
				hostQos := rdmaTypes.RDMAQoS{TOS: 51, TC: 5}
				cnsPath := "/proc/11142/ns/net"
				cns, _ := dummyNsMgr.GetNS(cnsPath)
				netconf := generateNetConfCmdAdd(netName, cIfname, auxDev, "", qos)
				args := generateArgs(cnsPath, cid, cIfname, &netconf)
				rdmaMgrMock.On("GetSystemRdmaMode").Return(rdma.RdmaSysModeExclusive, nil)
				rdmaMgrMock.On("GetRdmaDevsForAuxDev", auxDev).Return([]string{origRdmaDev}, nil)
				rdmaMgrMock.On("SetRdmaDevName", origRdmaDev, rdmaDev).Return(nil)
				rdmaMgrMock.On("MoveRdmaDevToNs", rdmaDev, cns).Return(nil)
				rdmaQoSManagerMock.On("LoadRdmaCniQoSConfig", qos).Return(nil)
				rdmaQoSManagerMock.On("GetRdmaDevQoS", origRdmaDev).Return(hostQos, qos, nil)
				rdmaQoSManagerMock.On("SetRdmaDevQoS", nil, origRdmaDev, rdmaTypes.RDMAQoS{TOS: 0, TC: qos.TC}).Return(nil)
				rdmaQoSManagerMock.On("SetRdmaDevQoS", cns, rdmaDev, rdmaTypes.RDMAQoS{TOS: qos.TOS, TC: 0}).Return(nil)
				stateCacheMock.On("GetStateRef", netName, cid, cIfname).Return(cache.StateRef("some-ref"))
				expectedState := generateRdmaNetState(auxDev, origRdmaDev, rdmaDev, hostQos)
				stateCacheMock.On("Save", mock.AnythingOfType("cache.StateRef"), &expectedState).Return(nil)
				err := plugin.CmdAdd(&args)
				Expect(err).ToNot(HaveOccurred())
				rdmaMgrMock.AssertExpectations(t)
				stateCacheMock.AssertExpectations(t)
			})
			It("Should succeed and move Rdma device associated with provided PCI DeviceID to Namespace with custom RDMA device name", func() {
				pciDev := "0000:04:00.5"
				netName := "rdma-net"
				cIfname := "net1"
				rdmaDev := rdmaDevPrefix + cIfname
				origRdmaDev := "mlx5_4"
				customRdmaDev := "custom-rdma"
				qos := rdmaTypes.RDMAQoS{TOS: 96, TC: 26}
				cid := "a1b2c3d4e5f6"
				cnsPath := "/proc/12444/ns/net"
				cns, _ := dummyNsMgr.GetNS(cnsPath)
				netconf := generateNetConfCmdAdd(netName, cIfname, pciDev, customRdmaDev, qos)
				args := generateArgs(cnsPath, cid, cIfname, &netconf)
				rdmaMgrMock.On("GetSystemRdmaMode").Return(rdma.RdmaSysModeExclusive, nil)
				rdmaMgrMock.On("GetRdmaDevsForPciDev", pciDev).Return([]string{origRdmaDev}, nil)
				rdmaMgrMock.On("SetRdmaDevName", origRdmaDev, customRdmaDev).Return(nil)
				rdmaDev = netconf.Args.CNI.RDMADeviceName
				rdmaQoSManagerMock.On("GetRdmaDevQoS", rdmaDev).Return(rdmaTypes.RDMAQoS{TOS: 0, TC: 0}, qos, nil)
				rdmaQoSManagerMock.On("SetRdmaDevQoS", nil, rdmaDev, rdmaTypes.RDMAQoS{TOS: 0, TC: qos.TC}).Return(nil)
				rdmaQoSManagerMock.On("SetRdmaDevQoS", cns, rdmaDev, rdmaTypes.RDMAQoS{TOS: qos.TOS, TC: 0}).Return(nil)
				rdmaMgrMock.On("MoveRdmaDevToNs", rdmaDev, cns).Return(nil)
				stateCacheMock.On("GetStateRef", netName, cid, cIfname).Return(cache.StateRef("some-ref"))
				expectedState := generateRdmaNetState(pciDev, origRdmaDev, rdmaDev, rdmaTypes.RDMAQoS{TOS: 0, TC: 0})
				stateCacheMock.On("Save", mock.AnythingOfType("cache.StateRef"), &expectedState).Return(nil)
				err := plugin.CmdAdd(&args)
				Expect(err).ToNot(HaveOccurred())
				rdmaMgrMock.AssertExpectations(t)
				stateCacheMock.AssertExpectations(t)
			})
		})
		// TODO(adrian): Add additional tests to cover bad flows / differen network configurations
	})

	Describe("Test CmdDel()", func() {
		It("removes cached state when the container namespace is already gone", func() {
			originalCacheDir := cache.CacheDir
			cache.CacheDir = GinkgoT().TempDir()
			DeferCleanup(func() { cache.CacheDir = originalCacheDir })
			plugin.stateCache = cache.NewStateCache()
			plugin.nsManager = nil
			plugin.rdmaManager = nil
			conf := generateNetConfCmdDel("rdma-net", rdmaTypes.RDMAQoS{})
			args := generateArgs("", "container-1", "net1", &conf)
			ref := plugin.stateCache.GetStateRef(conf.Name, args.ContainerID, args.IfName)
			state := generateRdmaNetState("0000:04:00.5", "mlx5_4", "mlx5_4", rdmaTypes.RDMAQoS{})
			Expect(plugin.stateCache.Save(ref, &state)).To(Succeed())
			rdmaQoSManagerMock.On("SetRdmaDevQoS", nil, "mlx5_4", rdmaTypes.RDMAQoS{}).Return(nil)

			Expect(plugin.CmdDel(&args)).To(Succeed())
			_, err := os.Stat(filepath.Join(cache.CacheDir, string(ref)))
			Expect(os.IsNotExist(err)).To(BeTrue(), "DEL must remove the cached network state")
			Expect(plugin.CmdDel(&args)).To(Succeed())
		})

		It("keeps DEL successful when cache deletion fails after the namespace is gone", func() {
			conf := generateNetConfCmdDel("rdma-cleanup-failure", rdmaTypes.RDMAQoS{})
			args := generateArgs("", "container-1", "net1", &conf)
			ref := cache.StateRef("some-ref")
			stateCacheMock.On("GetStateRef", conf.Name, args.ContainerID, args.IfName).Return(ref).Once()
			state := generateRdmaNetState("0000:04:00.5", "mlx5_4", "mlx5_4", rdmaTypes.RDMAQoS{})
			stateCacheMock.On("Load", ref, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
				*args.Get(1).(*rdmaTypes.RdmaNetState) = state
			}).Once()
			stateCacheMock.On("Delete", ref).Return(errors.New("cache is read-only")).Once()
			rdmaQoSManagerMock.On("SetRdmaDevQoS", nil, "mlx5_4", rdmaTypes.RDMAQoS{}).Return(nil)

			Expect(plugin.CmdDel(&args)).To(Succeed(), "a cache deletion failure must not fail DEL")
			Expect(stateCacheMock.AssertExpectations(GinkgoT())).To(BeTrue(), "DEL must perform the expected cache operations")
		})

		It("keeps DEL successful when cache deletion fails after device restoration", func() {
			conf := generateNetConfCmdDel("rdma-cleanup-failure", rdmaTypes.RDMAQoS{})
			args := generateArgs("/proc/12444/ns/net", "container-1", "net1", &conf)
			ref := cache.StateRef("some-ref")
			state := generateRdmaNetState("0000:04:00.5", "mlx5_4", "mlx5_4", rdmaTypes.RDMAQoS{})
			stateCacheMock.On("GetStateRef", conf.Name, args.ContainerID, args.IfName).Return(ref).Once()
			stateCacheMock.On("Load", ref, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
				*args.Get(1).(*rdmaTypes.RdmaNetState) = state
			}).Once()
			targetNs, err := dummyNsMgr.GetCurrentNS()
			Expect(err).NotTo(HaveOccurred(), "the restore fixture must provide the default namespace")
			rdmaMgrMock.On("MoveRdmaDevToNs", state.ContainerRdmaDevName, targetNs).Return(nil).Once()
			stateCacheMock.On("Delete", ref).Return(errors.New("cache is read-only")).Once()
			rdmaQoSManagerMock.On("SetRdmaDevQoS", nil, "mlx5_4", rdmaTypes.RDMAQoS{}).Return(nil)

			Expect(plugin.CmdDel(&args)).To(Succeed(), "a cache deletion failure must not retry an already-restored device")
			Expect(rdmaMgrMock.AssertExpectations(GinkgoT())).To(BeTrue(), "DEL must restore the device once")
			Expect(stateCacheMock.AssertExpectations(GinkgoT())).To(BeTrue(), "DEL must attempt cache cleanup after restoration")
		})

		It("preserves cached state when restoring the RDMA device fails", func() {
			conf := generateNetConfCmdDel("rdma-net", rdmaTypes.RDMAQoS{})
			args := generateArgs("/proc/12444/ns/net", "container-1", "net1", &conf)
			ref := cache.StateRef("some-ref")
			state := generateRdmaNetState("0000:04:00.5", "mlx5_4", "mlx5_4", rdmaTypes.RDMAQoS{})
			stateCacheMock.On("GetStateRef", conf.Name, args.ContainerID, args.IfName).Return(ref)
			stateCacheMock.On("Load", ref, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
				*args.Get(1).(*rdmaTypes.RdmaNetState) = state
			})
			targetNs, err := dummyNsMgr.GetCurrentNS()
			Expect(err).NotTo(HaveOccurred(), "the restore failure fixture must provide the default namespace")
			restoreErr := errors.New("restore failed")
			rdmaMgrMock.On("MoveRdmaDevToNs", state.ContainerRdmaDevName, targetNs).Return(restoreErr)

			err = plugin.CmdDel(&args)
			Expect(err).To(MatchError(ContainSubstring("restore failed")), "DEL must report device restoration failures")
			Expect(errors.Is(err, restoreErr)).To(BeTrue(), "DEL must preserve the device restoration error chain")
			Expect(stateCacheMock.AssertNotCalled(GinkgoT(), "Delete", mock.Anything)).To(BeTrue(),
				"DEL must retain cached state when device restoration fails")
			Expect(stateCacheMock.AssertExpectations(GinkgoT())).To(BeTrue(), "DEL must perform the expected cache operations")
			Expect(rdmaMgrMock.AssertExpectations(GinkgoT())).To(BeTrue(), "DEL must attempt to restore the RDMA device")
		})

		Context("Valid configuration provided", func() {
			It("Should succeed and move Rdma device associated with PCI net device back to sandbox namespace", func() {
				pciDev := "0000:04:00.5"
				netName := "rdma-net"
				rdmaDev := "mlx5_4"
				cIfname := "net1"
				containerRdmaDev := rdmaDevPrefix + cIfname
				cid := "a1b2c3d4e5f6"
				cnsPath := "/proc/12444/ns/net"
				cns, _ := dummyNsMgr.GetCurrentNS()
				qos := rdmaTypes.RDMAQoS{TOS: 96, TC: 33}
				rdmaState := generateRdmaNetState(pciDev, rdmaDev, containerRdmaDev, rdmaTypes.RDMAQoS{TOS: 0, TC: 0})
				netconf := generateNetConfCmdDel(netName, qos)
				args := generateArgs(cnsPath, cid, cIfname, &netconf)
				rdmaQoSManagerMock.On("LoadRdmaCniQoSConfig", qos).Return(nil)
				rdmaQoSManagerMock.On("SetRdmaDevQoS", nil, containerRdmaDev, rdmaState.RDMAQoS).Return(nil)
				stateCacheMock.On("GetStateRef", netName, cid, cIfname).Return(cache.StateRef("some-ref"))
				stateCacheMock.On("Load", mock.AnythingOfType("cache.StateRef"),
					mock.AnythingOfType("*types.RdmaNetState")).Return(nil).Run(func(args mock.Arguments) {
					arg := args.Get(1).(*rdmaTypes.RdmaNetState)
					*arg = rdmaState
				})
				rdmaMgrMock.On("MoveRdmaDevToNs", containerRdmaDev, cns).Return(nil)
				rdmaMgrMock.On("SetRdmaDevName", containerRdmaDev, rdmaDev).Return(nil)
				stateCacheMock.On("Delete", mock.AnythingOfType("cache.StateRef")).Return(nil)
				err := plugin.CmdDel(&args)
				Expect(err).ToNot(HaveOccurred())
				rdmaMgrMock.AssertExpectations(t)
				stateCacheMock.AssertExpectations(t)
			})
			It("Should succeed and move Rdma device associated with auxiliary device back to sandbox namespace", func() {
				auxDev := "mlx5_core.sf.6"
				netName := "rdma-net"
				rdmaDev := "mlx5_6"
				cIfname := "net2"
				containerRdmaDev := rdmaDevPrefix + cIfname
				cid := "a1b2c3d4e5f6"
				qos := rdmaTypes.RDMAQoS{TOS: 102, TC: 55}
				cnsPath := "/proc/12444/ns/net"
				cns, _ := dummyNsMgr.GetCurrentNS()
				rdmaState := generateRdmaNetState(auxDev, rdmaDev, containerRdmaDev, rdmaTypes.RDMAQoS{TOS: 0, TC: 0})
				netconf := generateNetConfCmdDel(netName, qos)
				args := generateArgs(cnsPath, cid, cIfname, &netconf)
				rdmaQoSManagerMock.On("LoadRdmaCniQoSConfig", qos).Return(nil)
				rdmaQoSManagerMock.On("SetRdmaDevQoS", nil, containerRdmaDev, rdmaState.RDMAQoS).Return(nil)
				stateCacheMock.On("GetStateRef", netName, cid, cIfname).Return(cache.StateRef("some-ref"))
				stateCacheMock.On("Load", mock.AnythingOfType("cache.StateRef"),
					mock.AnythingOfType("*types.RdmaNetState")).Return(nil).Run(func(args mock.Arguments) {
					arg := args.Get(1).(*rdmaTypes.RdmaNetState)
					*arg = rdmaState
				})
				rdmaMgrMock.On("MoveRdmaDevToNs", containerRdmaDev, cns).Return(nil)
				rdmaMgrMock.On("SetRdmaDevName", containerRdmaDev, rdmaDev).Return(nil)
				stateCacheMock.On("Delete", mock.AnythingOfType("cache.StateRef")).Return(nil)
				err := plugin.CmdDel(&args)
				Expect(err).ToNot(HaveOccurred())
				rdmaMgrMock.AssertExpectations(t)
				stateCacheMock.AssertExpectations(t)
			})
		})
		// TODO(adrian): Add additional tests to cover bad flows / different network configurations
	})

	Describe("Test CmdCheck()", func() {
		It("Should basically do nothing", func() {
			Expect(plugin.CmdCheck(nil)).To(Succeed())
		})
	})
})
