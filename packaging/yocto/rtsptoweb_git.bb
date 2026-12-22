SUMMARY = "RTSP camera relay with embedded browser players"
HOMEPAGE = "https://github.com/deepch/RTSPtoWeb"
LICENSE = "MIT"
LIC_FILES_CHKSUM = "file://src/github.com/deepch/RTSPtoWeb/LICENSE.md;md5=826b75214db940edcc76276ec466eed2"

GO_IMPORT = "github.com/deepch/RTSPtoWeb"
GO_INSTALL = "${GO_IMPORT}/cmd/rtsptoweb"
inherit go-mod

SRC_URI = "file://rtsptoweb"
S = "${UNPACKDIR}/rtsptoweb"
GOBUILDFLAGS:append = " -mod=vendor -buildvcs=false"
export GOTOOLCHAIN = "local"
export GOPROXY = "off"
export CGO_ENABLED = "0"

do_install() {
    install -d ${D}${bindir}
    install -m 0755 ${B}/${GO_BUILD_BINDIR}/rtsptoweb ${D}${bindir}/rtsptoweb
}
