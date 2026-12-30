/*
 * SPDX-FileCopyrightText: The uwuAOSP Project
 * SPDX-License-Identifier: Apache-2.0
 */

package kernel

import (
	"os"
	"os/exec"
	"path/filepath"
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
		"-j$${MEOW_KERNEL_JOBS:-",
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

func TestParallelExternalModulesJobserverRule(t *testing.T) {
	result := prepareForUwuKernelTest.RunTestWithBp(t, `
uwu_kernel {
	name: "kernel",
	kernel_dir: "kernel/test",
	kernel_arch: "arm64",
	image_name: "Image",
	clang_version: "clang-test",
	environment: [
		"TARGET_BOARD_PLATFORM=kalama",
	],
	config: {
		defconfig: "gki_defconfig",
	},
	modules: {
		enabled: true,
		external_module_root: "kernel/test-modules",
		external_modules: [
			"core",
			"dependent:all",
			"legacy:kbuild",
		],
	},
}
`)
	mod := result.ModuleForTests(t, "kernel", "android_arm64_armv8-a")
	modulesCmd := mod.Rule("kernel_modules").RuleParams.Command
	for _, needle := range []string{
		"modules_staging/intree",
		"DEPMOD=true modules_install",
		"TARGET_BOARD_PLATFORM=kalama python3",
		"gen_ext_modules_mk.py",
		"ext_modules.spec",
		"-j$${MEOW_KERNEL_JOBS:-",
		"-f out/soong/.intermediates/kernel/android_arm64_armv8-a/ext_modules.mk all",
		"-name '*.ko' | sort | while",
	} {
		if !strings.Contains(modulesCmd, needle) {
			t.Fatalf("expected kernel_modules command to contain %q, got:\n%s", needle, modulesCmd)
		}
	}
}

func TestGenExtModulesMkOrdersExtraSymbolsAndRunsJobserver(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if realWd, err := filepath.EvalSymlinks(wd); err == nil {
		wd = realWd
	}
	repoRoot := filepath.Clean(filepath.Join(wd, "..", "..", "..", "..", ".."))
	makeBin := filepath.Join(repoRoot, "prebuilts", "build-tools", "linux-x86", "bin", "make")
	if _, err := os.Stat(makeBin); err != nil {
		t.Skipf("prebuilt make not found at %s", makeBin)
	}

	tmp := t.TempDir()
	kernelSrc := filepath.Join(tmp, "kernel", "sm8550")
	extRoot := filepath.Join(tmp, "kernel", "sm8550-modules")
	buildRoot := filepath.Join(tmp, "out", "kbuild")
	if err := os.MkdirAll(kernelSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(buildRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	coreDir := filepath.Join(extRoot, "core")
	depDir := filepath.Join(extRoot, "ext")
	_ = os.MkdirAll(coreDir, 0o755)
	_ = os.MkdirAll(depDir, 0o755)

	_ = os.WriteFile(filepath.Join(coreDir, "Makefile"), []byte("all:\n\t@true\n"), 0o644)
	_ = os.WriteFile(filepath.Join(depDir, "Makefile"), []byte(
		"KBUILD_OPTIONS += KBUILD_EXTRA_SYMBOLS=$(M)/../core/Module.symvers\nall:\n\t@true\n",
	), 0o644)

	orderLog := filepath.Join(tmp, "order.log")
	subMk := filepath.Join(tmp, "sub.mk")
	_ = os.WriteFile(subMk, []byte(
		".PHONY: run\nrun:\n\t@printf '%s makeflags=%s path_ok=%s\\n' \"$(TAG)\" \"$(MAKEFLAGS)\" \"$${PATH:+yes}\" >> '"+orderLog+"'\n",
	), 0o644)

	specPath := filepath.Join(tmp, "ext_modules.spec")
	spec := strings.Join([]string{
		strings.Join([]string{
			"0",
			coreDir,
			"../sm8550-modules/core",
			filepath.Join(tmp, "staging", "000"),
			"PATH=/usr/bin:$PATH " + makeBin + " --no-print-directory -f " + subMk + " TAG=core_build run",
			"PATH=/usr/bin:$PATH " + makeBin + " --no-print-directory -f " + subMk + " TAG=core_install run",
		}, "\t"),
		strings.Join([]string{
			"1",
			depDir,
			"../sm8550-modules/ext",
			filepath.Join(tmp, "staging", "001"),
			"PATH=/usr/bin:$PATH " + makeBin + " --no-print-directory -f " + subMk + " TAG=ext_build run",
			"PATH=/usr/bin:$PATH " + makeBin + " --no-print-directory -f " + subMk + " TAG=ext_install run",
		}, "\t"),
	}, "\n") + "\n"
	if err := os.WriteFile(specPath, []byte(spec), 0o644); err != nil {
		t.Fatal(err)
	}

	scriptPath := filepath.Join(tmp, "gen_ext_modules_mk.py")
	if err := os.WriteFile(scriptPath, []byte(genExtModulesMkPythonScript), 0o755); err != nil {
		t.Fatal(err)
	}
	outMk := filepath.Join(tmp, "ext_modules.mk")

	genCmd := exec.Command("python3", scriptPath, specPath, outMk, makeBin, kernelSrc, buildRoot, "arm64")
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("gen_ext_modules_mk.py failed: %v\n%s", err, string(out))
	}

	mkBytes, err := os.ReadFile(outMk)
	if err != nil {
		t.Fatal(err)
	}
	mkText := string(mkBytes)
	if !strings.Contains(mkText, "ext_mod_001: ext_mod_000") {
		t.Fatalf("expected KBUILD_EXTRA_SYMBOLS dependency ext_mod_001: ext_mod_000 in generated Makefile:\n%s", mkText)
	}
	if !strings.Contains(mkText, "$$PATH") {
		t.Fatalf("expected shell variables to be escaped as $$PATH in generated Makefile:\n%s", mkText)
	}

	runCmd := exec.Command(makeBin, "-j4", "--no-print-directory", "-f", outMk, "all")
	if out, err := runCmd.CombinedOutput(); err != nil {
		t.Fatalf("executing generated ext_modules.mk failed: %v\n%s", err, string(out))
	}

	logBytes, err := os.ReadFile(orderLog)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logBytes)
	if !strings.Contains(logText, "jobserver-auth=") || !strings.Contains(logText, "path_ok=yes") {
		t.Fatalf("expected inherited jobserver-auth and preserved $PATH, got:\n%s", logText)
	}
	coreInstallIdx := strings.Index(logText, "core_install")
	extBuildIdx := strings.Index(logText, "ext_build")
	if coreInstallIdx < 0 || extBuildIdx < 0 || coreInstallIdx > extBuildIdx {
		t.Fatalf("expected core_install to complete before ext_build, got:\n%s", logText)
	}
}

