package com.hedioum.app

/** The Go library; see cmd/hedioum-android. Lives in the :vpn process only. */
object Core {
    init {
        System.loadLibrary("hedioum")
    }

    @JvmStatic external fun start(dir: String, key: ByteArray): String
    @JvmStatic external fun request(json: String): String
    @JvmStatic external fun network(json: String)
    @JvmStatic external fun next(): String
    @JvmStatic external fun answer(fd: Int)
    @JvmStatic external fun about(text: String)
}
