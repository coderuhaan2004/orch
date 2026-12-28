package llama

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Backends are the options the user can choose from. "" (no choice) means
// ChooseBackend picks one from the installed GPU drivers.
var Backends = []string{"cpu", "cuda", "vulkan", "metal"}

// ChooseBackend returns the user's choice if there is one. Otherwise it picks
// from the drivers.
// Only drivers are checked. If the build toolchain (nvcc, glslc, ...) is
// missing, the cmake error says so and Help is added to it.
func ChooseBackend(goos, choice string) (backend, note string) {
	if choice != "" {
		return choice, ""
	}
	switch {
	case goos == "darwin":
		return "metal", ""
	case hasNvidiaDriver(goos):
		return "cuda", ""
	case hasVulkanDriver(goos):
		return "vulkan", ""
	}
	return "cpu", "No GPU driver found, building for the CPU. To use the GPU:\n\n" + gpuHelp(goos)
}

func hasNvidiaDriver(goos string) bool {
	switch goos {
	case "linux":
		return exists("/proc/driver/nvidia/version") || has("nvidia-smi")
	case "windows":
		return has("nvidia-smi")
	}
	return false
}

func hasVulkanDriver(goos string) bool {
	switch goos {
	case "linux":
		// The loader alone is not enough: a driver (ICD) must be registered.
		return anyExists("/usr/share/vulkan/icd.d/*.json", "/etc/vulkan/icd.d/*.json")
	case "windows":
		return exists(filepath.Join(os.Getenv("SystemRoot"), "System32", "vulkan-1.dll"))
	case "android":
		// Phones ship their GPU driver in the system image.
		return anyExists("/system/lib64/libvulkan.so", "/vendor/lib64/hw/vulkan.*.so")
	}
	return false
}

// cmakeFlags are the configure flags for one OS and backend.
func cmakeFlags(goos, backend string) ([]string, error) {
	// curl and OpenSSL are only for downloading models, which Orch never does.
	f := []string{"-DGGML_RPC=ON", "-DLLAMA_CURL=OFF", "-DLLAMA_OPENSSL=OFF"}
	switch backend {
	case "cuda":
		if goos != "linux" && goos != "windows" {
			return nil, fmt.Errorf("CUDA is not supported on %s", goos)
		}
		f = append(f, "-DGGML_CUDA=ON")
	case "vulkan":
		f = append(f, "-DGGML_VULKAN=ON")
	case "metal":
		if goos != "darwin" {
			return nil, fmt.Errorf("Metal is only supported on macOS, not %s", goos)
		}
		// on by default on macOS
	case "cpu":
		if goos == "darwin" {
			f = append(f, "-DGGML_METAL=OFF")
		}
	default:
		return nil, fmt.Errorf("unknown backend %q, choose one of %s", backend, strings.Join(Backends, ", "))
	}
	return f, nil
}

// Help is what to install for a backend on an OS.
func Help(goos, backend string) string {
	key := goos + "/" + backend
	if h, ok := help[key]; ok {
		return h
	}
	if backend == "cpu" {
		return help["cpu"]
	}
	return fmt.Sprintf("%s is not supported on %s. Choose another backend (%s).", backend, goos, strings.Join(Backends, ", "))
}

// gpuHelp lists every GPU option for an OS, for when no driver was found.
func gpuHelp(goos string) string {
	switch goos {
	case "linux", "windows":
		return "NVIDIA GPU:\n" + help[goos+"/cuda"] + "\n\nAMD or Intel GPU:\n" + help[goos+"/vulkan"]
	case "android":
		return help["android/vulkan"]
	}
	return help["cpu"]
}

var help = map[string]string{
	"cpu": `Install git, cmake, a C++ compiler and Python 3:
  Debian/Ubuntu: sudo apt install git cmake build-essential python3
  Fedora:        sudo dnf install git cmake gcc-c++ python3
  macOS:         xcode-select --install && brew install cmake python
  Windows:       winget install Git.Git Kitware.CMake Python.Python.3.12 Microsoft.VisualStudio.2022.BuildTools
                 (in the installer, select "Desktop development with C++")
  Termux:        pkg install git cmake clang make python`,

	"linux/cuda": `1. Install the NVIDIA driver and reboot. Check: nvidia-smi
     Ubuntu: sudo ubuntu-drivers install
2. Install the CUDA toolkit. Check: nvcc --version
     Ubuntu: sudo apt install nvidia-cuda-toolkit
     Others: https://developer.nvidia.com/cuda-downloads`,

	"windows/cuda": `1. Install the NVIDIA driver: https://www.nvidia.com/Download/index.aspx
   Check: nvidia-smi
2. Install Visual Studio 2022 Build Tools with "Desktop development with C++".
3. Install the CUDA toolkit (after Visual Studio): https://developer.nvidia.com/cuda-downloads
   Check: nvcc --version`,

	"linux/vulkan": `1. Install a Vulkan driver. Check: vulkaninfo --summary
     AMD/Intel (Mesa): sudo apt install mesa-vulkan-drivers vulkan-tools
2. Install the Vulkan headers and shader compiler:
     Ubuntu 24.04+: sudo apt install libvulkan-dev glslc
     Others: the Vulkan SDK from https://vulkan.lunarg.com`,

	"windows/vulkan": `1. Install the latest driver from your GPU vendor (AMD, Intel or NVIDIA).
2. Install the Vulkan SDK: https://vulkan.lunarg.com
   Check: vulkaninfo --summary`,

	"android/vulkan": `The phone must ship a Vulkan driver (most phones since 2018 do;
check that /system/lib64/libvulkan.so exists). Then, in Termux:
  pkg install vulkan-headers vulkan-loader-android shaderc vulkan-tools
Check: vulkaninfo --summary
Phone Vulkan drivers often fail with llama.cpp. If the build or rpc-server
fails, choose the "cpu" backend.`,

	"darwin/metal": `Install the Xcode command line tools: xcode-select --install
Metal works on every Mac with Apple silicon and most recent Intel Macs.`,
}

func has(bin string) bool {
	_, err := exec.LookPath(bin)
	return err == nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func anyExists(patterns ...string) bool {
	for _, p := range patterns {
		if m, _ := filepath.Glob(p); len(m) > 0 {
			return true
		}
	}
	return false
}
