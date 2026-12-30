/*
 * SPDX-FileCopyrightText: The uwuAOSP Project
 * SPDX-License-Identifier: Apache-2.0
 */

package kernel

import (
	"strings"
	"testing"

	"github.com/google/blueprint/proptools"

	"android/soong/android"
	platformkernel "android/soong/kernel"
	"android/soong/phony"
)

var prepareForUwuKernelTest = android.GroupFixturePreparers(
	android.PrepareForTestWithArchMutator,
	android.PrepareForTestWithDefaults,
	phony.PrepareForTestWithPhony,
	platformkernel.PrepareForTestWithPrebuiltKernelModules,
	android.PrepareForTestWithHostTools("dir_to_depfile", "kernel_modules_builder", "zipsync", "soong_zip", "merge_zips", "depmod"),
	android.FixtureRegisterWithContext(func(ctx android.RegistrationContext) {
		ctx.RegisterModuleType("uwu_kernel", kernelFactory)
		ctx.RegisterModuleType("uwu_kernel_headers", kernelHeadersFactory)
	}),
	android.FixtureMergeMockFs(android.MockFS{
		"kernel/test/Makefile":                                 []byte("VERSION = 5\nPATCHLEVEL = 15\n"),
		"kernel/test/include/uapi/linux/types.h":               nil,
		"kernel/test/arch/arm64/configs/gki_defconfig":         nil,
		"kernel/test/drivers/foo/foo.c":                        nil,
		"vendor/uwu/build/tools/clean_headers.sh":              nil,
		"vendor/uwu/build/tools/merge_dtbs.py":                 nil,
		"bionic/libc/kernel/tools/clean_header.py":             nil,
		"prebuilts/clang/host/linux-x86/clang-test/bin/clang":  nil,
		"prebuilts/gcc/linux-x86/host/x86_64-linux-glibc2.17-4.8/sysroot/usr/include/stdio.h": nil,
	}),
)

func TestSeparateDeviceTreeOmitsDuplicateDtbsInKernelImage(t *testing.T) {
	result := prepareForUwuKernelTest.RunTestWithBp(t, `
uwu_kernel {
	name: "kernel",
	kernel_dir: "kernel/test",
	kernel_arch: "arm64",
	image_name: "Image",
	clang_version: "clang-test",
	config: {
		defconfig: "gki_defconfig",
	},
	dtb: {
		enabled: true,
		qcom_merge: true,
		target: "dtbs",
	},
	dtbo: {
		enabled: true,
		target: "dtbs",
	},
}
`)
	mod := result.ModuleForTests(t, "kernel", "android_arm64_armv8-a")
	imageCmd := mod.Rule("kernel_image").RuleParams.Command
	if strings.Contains(imageCmd, " dtbs") {
		t.Fatalf("expected kernel_image rule to omit duplicate dtbs pass when dtb/dtbo rules are enabled, got:\n%s", imageCmd)
	}
	qcomDtCmd := mod.Rule("kernel_qcom_dt").RuleParams.Command
	if !strings.Contains(qcomDtCmd, " dtbs") {
		t.Fatalf("expected kernel_qcom_dt rule to build dtbs, got:\n%s", qcomDtCmd)
	}
}

func TestUapiHeaderStampIsolatesDriverSourcesAndFollowsSymlinks(t *testing.T) {
	result := prepareForUwuKernelTest.RunTestWithBp(t, `
uwu_kernel {
	name: "kernel",
	kernel_dir: "kernel/test",
	kernel_arch: "arm64",
	image_name: "Image",
	clang_version: "clang-test",
	config: {
		defconfig: "gki_defconfig",
	},
}
`)
	mod := result.ModuleForTests(t, "kernel", "android_arm64_armv8-a")
	sourceDepsCmd := mod.Rule("kernel_source_deps").RuleParams.Command
	if !strings.Contains(sourceDepsCmd, "-follow-symlinks") || !strings.Contains(sourceDepsCmd, "-exclude-dir .git") {
		t.Fatalf("expected kernel_source_deps to follow symlinks and exclude .git, got:\n%s", sourceDepsCmd)
	}

	headerSourceCmd := mod.Rule("kernel_header_source_deps").RuleParams.Command
	if strings.Contains(headerSourceCmd, "kernel/test/drivers") {
		t.Fatalf("expected kernel_header_source_deps to omit non-header drivers directory, got:\n%s", headerSourceCmd)
	}
	if !strings.Contains(headerSourceCmd, "kernel/test/include") {
		t.Fatalf("expected kernel_header_source_deps to track kernel/test/include, got:\n%s", headerSourceCmd)
	}

	headersRule := mod.Rule("kernel_headers")
	if !headersRule.RuleParams.Restat {
		t.Fatal("expected kernel_headers rule to enable Restat")
	}
	for _, imp := range headersRule.Implicits.Strings() {
		if strings.HasSuffix(imp, "/source_deps/source.timestamp") {
			t.Fatalf("expected kernel_headers not to depend on full source.timestamp, got implicits: %v", headersRule.Implicits.Strings())
		}
	}
}

func TestHermeticHostFlagsCcacheAndSysrootSelection(t *testing.T) {
	result515 := android.GroupFixturePreparers(
		prepareForUwuKernelTest,
		android.FixtureMergeEnv(map[string]string{
			"USE_CCACHE":  "1",
			"CCACHE_EXEC": "/usr/bin/ccache",
		}),
		android.FixtureModifyProductVariables(func(variables android.FixtureProductVariables) {
			variables.BoardKernelVersion = proptools.StringPtr("5.15")
		}),
	).RunTestWithBp(t, `
uwu_kernel {
	name: "kernel",
	kernel_dir: "kernel/test",
	kernel_arch: "arm64",
	image_name: "Image",
	clang_version: "clang-test",
	config: {
		defconfig: "gki_defconfig",
	},
}
`)
	cmd515 := result515.ModuleForTests(t, "kernel", "android_arm64_armv8-a").Rule("kernel_image").RuleParams.Command
	for _, needle := range []string{
		"BISON_PKGDATADIR=",
		"LD_LIBRARY_PATH=",
		"'HOSTCFLAGS=--sysroot=",
		"prebuilts/kernel-build-tools/linux-x86/include'",
		"'HOSTLDFLAGS=--sysroot=",
		"'CC=/usr/bin/ccache clang'",
		"-j$${UNI_KERNEL_JOBS:-",
	} {
		if !strings.Contains(cmd515, needle) {
			t.Fatalf("expected 5.15 kernel command to contain %q, got:\n%s", needle, cmd515)
		}
	}

	result612 := android.GroupFixturePreparers(
		prepareForUwuKernelTest,
		android.FixtureModifyProductVariables(func(variables android.FixtureProductVariables) {
			variables.BoardKernelVersion = proptools.StringPtr("6.12")
		}),
	).RunTestWithBp(t, `
uwu_kernel {
	name: "kernel",
	kernel_dir: "kernel/test",
	kernel_arch: "arm64",
	image_name: "Image",
	clang_version: "clang-test",
	config: {
		defconfig: "gki_defconfig",
	},
}
`)
	cmd612 := result612.ModuleForTests(t, "kernel", "android_arm64_armv8-a").Rule("kernel_image").RuleParams.Command
	if strings.Contains(cmd612, "--sysroot=") {
		t.Fatalf("expected 6.12+ kernel to use host libc sysroot instead of glibc2.17, got:\n%s", cmd612)
	}
	if !strings.Contains(cmd612, "HOSTCFLAGS=-Iprebuilts/kernel-build-tools/linux-x86/include") {
		t.Fatalf("expected 6.12+ kernel to retain prebuilt host include dir, got:\n%s", cmd612)
	}
}
