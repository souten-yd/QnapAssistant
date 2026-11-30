#!/usr/bin/env bash
# Builds the optional Vulkan (iGPU) llama-server and a relocatable bundle of the runtime it needs:
#   x86_64/bin/vulkan/llama-server        dynamically linked, CPU code pinned to goldmont (no AVX) like the static build
#   x86_64/bin/vulkan/lib/                bundled glibc + ld.so + libvulkan + Mesa ANV (Intel) driver + their dependencies
#   x86_64/bin/vulkan/icd/intel_icd.json  Vulkan ICD manifest that points at the bundled ANV driver
# The bundle is started through its own ld.so (see admin/gpu.go), so the QTS glibc version does not matter.
# Build host must be Debian/Ubuntu-like with: cmake ninja-build g++ git glslc libvulkan-dev spirv-headers mesa-vulkan-drivers
set -euo pipefail

LLAMA_CPP_COMMIT="${LLAMA_CPP_COMMIT:-bb5aacd61dd8e3dd3ab500e8ea5ecdae40b25823}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC="${LLAMA_SRC:-$ROOT/.build/llama.cpp-vulkan}"
BUILD="$SRC/build"
DEST="$ROOT/x86_64/bin/vulkan"

if [ ! -d "$SRC/.git" ]; then
  mkdir -p "$(dirname "$SRC")"
  git clone --filter=blob:none https://github.com/ggml-org/llama.cpp.git "$SRC"
fi
git -C "$SRC" checkout --detach --force "$LLAMA_CPP_COMMIT"
git -C "$SRC" reset --hard "$LLAMA_CPP_COMMIT"
for patch in "$ROOT"/scripts/llama-patches/*.patch; do
  [ -e "$patch" ] || continue
  git -C "$SRC" apply "$patch"
  echo "Applied $(basename "$patch")"
done

cmake -S "$SRC" -B "$BUILD" -G Ninja \
  -DCMAKE_BUILD_TYPE=Release \
  -DBUILD_SHARED_LIBS=OFF \
  -DGGML_NATIVE=OFF \
  -DCMAKE_C_FLAGS="-march=goldmont" \
  -DCMAKE_CXX_FLAGS="-march=goldmont" \
  -DGGML_SSE42=ON -DGGML_AVX=OFF -DGGML_AVX_VNNI=OFF -DGGML_AVX2=OFF -DGGML_BMI2=OFF \
  -DGGML_AVX512=OFF -DGGML_AVX512_VBMI=OFF -DGGML_AVX512_VNNI=OFF -DGGML_AVX512_BF16=OFF \
  -DGGML_FMA=OFF -DGGML_F16C=OFF -DGGML_OPENMP=OFF -DGGML_BLAS=OFF -DGGML_LLAMAFILE=OFF \
  -DGGML_CUDA=OFF -DGGML_HIP=OFF -DGGML_VULKAN=ON \
  -DLLAMA_CURL=OFF -DLLAMA_OPENSSL=OFF -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF
cmake --build "$BUILD" --target llama-server -j"$(nproc)"

rm -rf "$DEST"
mkdir -p "$DEST/lib" "$DEST/icd"
cp "$BUILD/bin/llama-server" "$DEST/llama-server"

libdir="$(dirname "$(ldconfig -p | awk '/libvulkan_intel\.so/ {print $NF; exit}')")"
[ -f "$libdir/libvulkan_intel.so" ] || { echo "libvulkan_intel.so not found (install mesa-vulkan-drivers)" >&2; exit 1; }

# Copy a binary's shared-library closure (including ld.so and libc) into lib/.
copy_deps() {
  ldd "$1" | awk '/=> \// {print $3} /^[[:space:]]*\/.*ld-linux/ {print $1}' | while read -r lib; do
    [ -e "$lib" ] && cp -L --update=none "$lib" "$DEST/lib/"
  done
}
cp -L "$libdir/libvulkan_intel.so" "$DEST/lib/"
cp -L "$(ldconfig -p | awk '/libvulkan\.so\.1 / {print $NF; exit}')" "$DEST/lib/libvulkan.so.1"
for f in "$DEST/llama-server" "$DEST/lib/libvulkan_intel.so" "$DEST/lib/libvulkan.so.1"; do copy_deps "$f"; done
cp -L --update=none /lib64/ld-linux-x86-64.so.2 "$DEST/lib/"
chmod u+w "$DEST"/lib/*
strip --strip-unneeded "$DEST/llama-server" "$DEST"/lib/*.so* 2>/dev/null || true

cat > "$DEST/icd/intel_icd.json" <<'JSON'
{
  "file_format_version": "1.0.1",
  "ICD": { "library_path": "libvulkan_intel.so", "api_version": "1.3.0" }
}
JSON
# Record the bundled driver version for diagnostics.
{ for pkg in mesa-vulkan-drivers libc6 libvulkan1; do dpkg-query -W -f='${Package} ${Version}\n' "$pkg"; done; } > "$DEST/VERSIONS" 2>/dev/null || true
du -sh "$DEST"
