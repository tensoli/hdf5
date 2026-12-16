#!/usr/bin/env bash
set -euo pipefail

prefix="$HOME/reference"
if ! command -v ninja >/dev/null; then
  sudo apt-get update
  sudo apt-get install -y ninja-build
fi
tag="$VERSION"
if [[ $VERSION == 1.* ]]; then
  tag="hdf5_$VERSION"
fi
build() {
  local repo=$1 ref=$2
  shift 2
  mkdir -p "$repo"
  curl --fail --silent --show-error --location --retry 3 \
    "https://codeload.github.com/$repo/tar.gz/refs/tags/$ref" |
    tar xz --strip-components=1 -C "$repo"
  cmake -S "$repo" -B "$repo/build" -G Ninja \
    -DCMAKE_INSTALL_PREFIX="$prefix" -DCMAKE_INSTALL_LIBDIR=lib \
    -DCMAKE_BUILD_TYPE=Release -DCMAKE_C_FLAGS_RELEASE="-O1 -DNDEBUG" \
    -DBUILD_SHARED_LIBS=ON -DBUILD_TESTING=OFF "$@"
  cmake --build "$repo/build" --parallel 4 --target install
}

build HDFGroup/hdf5 "$tag" -DBUILD_STATIC_LIBS=OFF \
  -DHDF5_BUILD_EXAMPLES=OFF -DHDF5_BUILD_TOOLS=ON -DHDF5_BUILD_HL_LIB=ON \
  -DHDF5_ENABLE_Z_LIB_SUPPORT=ON -DHDF5_ENABLE_ZLIB_SUPPORT=ON \
  -DHDF5_ENABLE_SZIP_SUPPORT=OFF
export PATH="$prefix/bin:$PATH" LD_LIBRARY_PATH="$prefix/lib" PKG_CONFIG_PATH="$prefix/lib/pkgconfig"
build Unidata/netcdf-c v4.10.1 -DCMAKE_PREFIX_PATH="$prefix" -DHDF5_ROOT="$prefix" \
  -DNETCDF_ENABLE_TESTS=OFF -DNETCDF_ENABLE_DAP=OFF -DNETCDF_ENABLE_NCZARR=OFF \
  -DNETCDF_ENABLE_HDF5=ON -DNETCDF_BUILD_UTILITIES=ON
