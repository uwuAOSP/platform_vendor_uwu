//
// SPDX-FileCopyrightText: The uwuAOSP Project
// SPDX-License-Identifier: Apache-2.0
//

package ksu

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/google/blueprint"
	"github.com/google/blueprint/proptools"

	"android/soong/android"
	uwukernel "uwu/soong/kernel"
)

var pctx = android.NewPackageContext("uwu/soong/ksu")

func init() {
	android.RegisterModuleType("uwu_ksu", ksuFactory)
}

type ksuDepTagType struct {
	blueprint.BaseDependencyTag
}

var (
	ksuInputDepTag  = ksuDepTagType{}
	initRealDepTag  = ksuDepTagType{}
	ksuKernelDepTag = ksuDepTagType{}
)

type ksuModuleSpecProperties struct {
	// GKI KMI version (for example "android13-5.15") used to select the matching
	// prebuilt KernelSU LKM from vendor/uwu-prebuilts/ksu when neither src nor kernel is set.
	// Optional metadata when src or kernel is provided.
	Kmi *string

	// Custom kernelsu.ko path or module reference (for example ":kernelsu_module").
	// Mutually exclusive with kernel.
	Src *string `android:"path"`

	// Source uwu_kernel module (for example ":kernel") whose Kbuild tree and toolchain
	// are reused to compile kernelsu.ko out-of-tree from source. Mutually exclusive with src.
	Kernel *string

	// Source-root-relative directory containing the KernelSU kernel module Kbuild/Makefile
	// (for example "//external/BakaSU/kernel" or "external/BakaSU/kernel").
	// Required when kernel is set.
	Source *string
}

type ksuProperties struct {
	// Optional custom ksuinit binary (source file or ":module").
	// Defaults to the prebuilt ksuinit for the target device architecture.
	Init *string `android:"path"`

	// KernelSU LKM source specification.
	Module ksuModuleSpecProperties
}

type ksuModule struct {
	android.ModuleBase

	properties  ksuProperties
	outputFile  android.Path
	installPath android.InstallPath
}

func ksuFactory() android.Module {
	m := &ksuModule{}
	m.AddProperties(&m.properties)
	android.InitAndroidArchModule(m, android.DeviceSupported, android.MultilibFirst)
	android.AddLoadHook(m, func(ctx android.LoadHookContext) {
		m.loadHook(ctx)
	})
	return m
}

func ksuArchFor(arch android.ArchType) (string, bool) {
	switch arch {
	case android.Arm64:
		return "aarch64", true
	case android.X86_64:
		return "x86_64", true
	default:
		return "", false
	}
}

func (m *ksuModule) loadHook(ctx android.LoadHookContext) {
	kmi := strings.TrimSpace(proptools.String(m.properties.Module.Kmi))
	src := strings.TrimSpace(proptools.String(m.properties.Module.Src))
	kernel := strings.TrimSpace(proptools.String(m.properties.Module.Kernel))
	source := strings.TrimSpace(proptools.String(m.properties.Module.Source))

	if src != "" && kernel != "" {
		ctx.PropertyErrorf("module.kernel", "module.src and module.kernel are mutually exclusive")
		return
	}
	if kernel != "" && source == "" {
		ctx.PropertyErrorf("module.source", "must be set when module.kernel is specified (for example \"//external/BakaSU/kernel\")")
		return
	}
	if source != "" && kernel == "" {
		ctx.PropertyErrorf("module.source", "is only valid together with module.kernel")
		return
	}
	if kmi == "" && src == "" && kernel == "" {
		ctx.PropertyErrorf("module", "one of module.kmi, module.src, or module.kernel must be set")
		return
	}

	initRealName := ctx.ModuleName() + "_init_real"
	koName := ctx.ModuleName() + "_ko"

	ctx.AppendProperties(&struct {
		Ramdisk   *bool
		Overrides []string
		Required  []string
	}{
		Ramdisk:   proptools.BoolPtr(true),
		Overrides: []string{"init_first_stage"},
		Required:  []string{"adb_debug.prop", initRealName, koName},
	})

	ctx.CreateModule(ksuInitRealFactory, &struct {
		Name    *string
		Ramdisk *bool
	}{
		Name:    proptools.StringPtr(initRealName),
		Ramdisk: proptools.BoolPtr(true),
	})

	koProps := &ksuKoProperties{}
	if src != "" {
		koProps.Src = proptools.StringPtr(src)
	} else if kernel != "" {
		koProps.Kernel = proptools.StringPtr(kernel)
		koProps.Source = proptools.StringPtr(source)
	} else {
		koProps.Kmi = proptools.StringPtr(kmi)
	}
	ctx.CreateModule(ksuKoFactory, &struct {
		Name    *string
		Ramdisk *bool
	}{
		Name:    proptools.StringPtr(koName),
		Ramdisk: proptools.BoolPtr(true),
	}, koProps)
}

func (m *ksuModule) InstallInRoot() bool {
	return true
}

func (m *ksuModule) DepsMutator(ctx android.BottomUpMutatorContext) {
	if m.properties.Init != nil {
		return
	}
	ksuArch, ok := ksuArchFor(ctx.Arch().ArchType)
	if !ok {
		ctx.ModuleErrorf("unsupported target arch %q for prebuilt ksuinit; set init explicitly", ctx.Arch().ArchType.String())
		return
	}
	initModule := "uwu_ksu_init_" + ksuArch
	if !ctx.OtherModuleExists(initModule) {
		ctx.ModuleErrorf("missing prebuilt ksuinit module %q for arch %s", initModule, ksuArch)
		return
	}
	ctx.AddFarVariationDependencies(nil, ksuInputDepTag, initModule)
}

func (m *ksuModule) GenerateAndroidBuildActions(ctx android.ModuleContext) {
	if m.properties.Init != nil {
		m.outputFile = android.PathForModuleSrc(ctx, proptools.String(m.properties.Init))
	} else {
		ctx.VisitDirectDepsProxyWithTag(ksuInputDepTag, func(dep android.ModuleProxy) {
			m.outputFile = android.OutputFileForModule(ctx, dep, "")
		})
	}
	if m.outputFile == nil {
		ctx.ModuleErrorf("failed to resolve ksuinit input")
		return
	}

	m.installPath = android.PathForModuleInstall(ctx)
	ctx.InstallExecutable(m.installPath, "init", m.outputFile)
	ctx.SetOutputFiles(android.Paths{m.outputFile}, "")
}

func (m *ksuModule) AndroidMkEntries() []android.AndroidMkEntries {
	return []android.AndroidMkEntries{{
		Class:      "EXECUTABLES",
		OutputFile: android.OptionalPathForPath(m.outputFile),
		ExtraEntries: []android.AndroidMkExtraEntriesFunc{
			func(ctx android.AndroidMkExtraEntriesContext, entries *android.AndroidMkEntries) {
				entries.SetString("LOCAL_MODULE_PATH", m.installPath.String())
				entries.SetString("LOCAL_INSTALLED_MODULE_STEM", "init")
				entries.SetBool("LOCAL_UNINSTALLABLE_MODULE", false)
				entries.AddStrings("LOCAL_OVERRIDES_PACKAGES", "init_first_stage")
			},
		},
	}}
}

type ksuInitRealModule struct {
	android.ModuleBase

	outputFile  android.Path
	installPath android.InstallPath
}

func ksuInitRealFactory() android.Module {
	m := &ksuInitRealModule{}
	android.InitAndroidArchModule(m, android.DeviceSupported, android.MultilibFirst)
	return m
}

func (m *ksuInitRealModule) InstallInRoot() bool {
	return true
}

func (m *ksuInitRealModule) DepsMutator(ctx android.BottomUpMutatorContext) {
	variations := append(
		append([]blueprint.Variation(nil), ctx.Target().Variations()...),
		blueprint.Variation{
			Mutator:   "image",
			Variation: android.RamdiskVariation,
		},
	)
	ctx.AddFarVariationDependencies(variations, initRealDepTag, "init_first_stage")
}

func (m *ksuInitRealModule) GenerateAndroidBuildActions(ctx android.ModuleContext) {
	ctx.VisitDirectDepsProxyWithTag(initRealDepTag, func(dep android.ModuleProxy) {
		m.outputFile = android.OutputFileForModule(ctx, dep, "")
	})
	if m.outputFile == nil {
		ctx.ModuleErrorf("failed to resolve init_first_stage output")
		return
	}

	m.installPath = android.PathForModuleInstall(ctx)
	ctx.InstallExecutable(m.installPath, "init.real", m.outputFile)
	ctx.SetOutputFiles(android.Paths{m.outputFile}, "")
}

func (m *ksuInitRealModule) AndroidMkEntries() []android.AndroidMkEntries {
	return []android.AndroidMkEntries{{
		Class:      "EXECUTABLES",
		OutputFile: android.OptionalPathForPath(m.outputFile),
		ExtraEntries: []android.AndroidMkExtraEntriesFunc{
			func(ctx android.AndroidMkExtraEntriesContext, entries *android.AndroidMkEntries) {
				entries.SetString("LOCAL_MODULE_PATH", m.installPath.String())
				entries.SetString("LOCAL_INSTALLED_MODULE_STEM", "init.real")
				entries.SetBool("LOCAL_UNINSTALLABLE_MODULE", false)
			},
		},
	}}
}

type ksuKoProperties struct {
	Kmi    *string
	Src    *string `android:"path"`
	Kernel *string
	Source *string
}

type ksuKoModule struct {
	android.ModuleBase

	properties  ksuKoProperties
	outputFile  android.Path
	installPath android.InstallPath
}

func ksuKoFactory() android.Module {
	m := &ksuKoModule{}
	m.AddProperties(&m.properties)
	android.InitAndroidArchModule(m, android.DeviceSupported, android.MultilibFirst)
	return m
}

func (m *ksuKoModule) InstallInRoot() bool {
	return true
}

func (m *ksuKoModule) DepsMutator(ctx android.BottomUpMutatorContext) {
	if m.properties.Src != nil {
		return
	}
	if m.properties.Kernel != nil {
		kernelMod := strings.TrimPrefix(proptools.String(m.properties.Kernel), ":")
		ctx.AddFarVariationDependencies(ctx.Target().Variations(), ksuKernelDepTag, kernelMod)
		return
	}
	kmi := proptools.String(m.properties.Kmi)
	ksuArch, ok := ksuArchFor(ctx.Arch().ArchType)
	if !ok {
		ctx.PropertyErrorf("kmi", "unsupported target arch %q for prebuilt KernelSU LKM; set module.src or module.kernel explicitly", ctx.Arch().ArchType.String())
		return
	}
	lkmModule := fmt.Sprintf("uwu_ksu_lkm_%s_%s", ksuArch, kmi)
	if !ctx.OtherModuleExists(lkmModule) {
		ctx.PropertyErrorf("kmi", "prebuilt KernelSU LKM module %q not found for arch %s and KMI %q", lkmModule, ksuArch, kmi)
		return
	}
	ctx.AddFarVariationDependencies(nil, ksuInputDepTag, lkmModule)
}

func (m *ksuKoModule) buildFromKernelSource(ctx android.ModuleContext) android.Path {
	var kernelInfo uwukernel.KernelBuildInfo
	var hasKernelInfo bool
	ctx.VisitDirectDepsProxyWithTag(ksuKernelDepTag, func(dep android.ModuleProxy) {
		kernelInfo, hasKernelInfo = android.OtherModuleProvider(ctx, dep, uwukernel.KernelBuildInfoProvider)
	})
	if !hasKernelInfo {
		ctx.PropertyErrorf("kernel", "module %q does not provide source kernel build info (prebuilt kernels cannot compile out-of-tree modules)", proptools.String(m.properties.Kernel))
		return nil
	}

	rawSource := strings.TrimSpace(proptools.String(m.properties.Source))
	sourceDir := filepath.Clean(strings.TrimPrefix(rawSource, "//"))
	if sourceDir == "." || sourceDir == "" || filepath.IsAbs(sourceDir) || strings.HasPrefix(sourceDir, "..") {
		ctx.PropertyErrorf("source", "%q must be a source-root-relative directory (for example \"//external/BakaSU/kernel\")", rawSource)
		return nil
	}

	srcFiles, err := ctx.GlobWithDeps(filepath.Join(sourceDir, "**/*"), []string{
		filepath.Join(sourceDir, ".git/**"),
	})
	if err != nil {
		ctx.PropertyErrorf("source", "failed to scan %q: %s", sourceDir, err)
		return nil
	}
	if len(srcFiles) == 0 {
		ctx.PropertyErrorf("source", "directory %q does not exist or contains no files", sourceDir)
		return nil
	}
	inputs := android.PathsForSource(ctx, srcFiles)

	top := ctx.Config().Getenv("TOP")
	absPath := func(path string) string {
		if filepath.IsAbs(path) || top == "" {
			return path
		}
		return filepath.Join(top, path)
	}

	stagedSrc := android.PathForModuleOut(ctx, "src")
	outKo := android.PathForModuleOut(ctx, "kernelsu.ko")

	rule := android.NewRuleBuilder(pctx, ctx).SandboxDisabled()
	cmd := rule.Command().
		Text("set -e;").
		Text("rm -rf").Text(stagedSrc.String()).
		Text("&& mkdir -p").Text(stagedSrc.String()).
		Text("&& cp -a").Text(sourceDir + "/.").Text(stagedSrc.String()).
		Text("&&").Text(kernelInfo.MakeCommandPrefix).
		Text("M=" + absPath(stagedSrc.String())).
		Text("CONFIG_KSU=m").
		Text("modules").
		Text("&& cp").Text(filepath.Join(stagedSrc.String(), "kernelsu.ko")).Output(outKo)
	cmd.Implicit(kernelInfo.Dependency).Implicits(inputs)
	rule.Build("kernelsu_ko", "KernelSU LKM")

	return outKo
}

func (m *ksuKoModule) GenerateAndroidBuildActions(ctx android.ModuleContext) {
	if m.properties.Src != nil {
		m.outputFile = android.PathForModuleSrc(ctx, proptools.String(m.properties.Src))
	} else if m.properties.Kernel != nil {
		m.outputFile = m.buildFromKernelSource(ctx)
		if m.outputFile == nil {
			return
		}
	} else {
		ctx.VisitDirectDepsProxyWithTag(ksuInputDepTag, func(dep android.ModuleProxy) {
			m.outputFile = android.OutputFileForModule(ctx, dep, "")
		})
	}
	if m.outputFile == nil {
		ctx.ModuleErrorf("failed to resolve kernelsu.ko input")
		return
	}

	m.installPath = android.PathForModuleInstall(ctx)
	ctx.InstallFile(m.installPath, "kernelsu.ko", m.outputFile)
	ctx.SetOutputFiles(android.Paths{m.outputFile}, "")
}

func (m *ksuKoModule) AndroidMkEntries() []android.AndroidMkEntries {
	return []android.AndroidMkEntries{{
		Class:      "ETC",
		OutputFile: android.OptionalPathForPath(m.outputFile),
		ExtraEntries: []android.AndroidMkExtraEntriesFunc{
			func(ctx android.AndroidMkExtraEntriesContext, entries *android.AndroidMkEntries) {
				entries.SetString("LOCAL_MODULE_PATH", m.installPath.String())
				entries.SetString("LOCAL_INSTALLED_MODULE_STEM", "kernelsu.ko")
				entries.SetBool("LOCAL_UNINSTALLABLE_MODULE", false)
			},
		},
	}}
}
