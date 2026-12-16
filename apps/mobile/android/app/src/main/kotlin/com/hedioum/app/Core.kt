package com.hedioum.app

/** Below filesDir: where the library leaves a verified update, as [UPDATE_FILE] (client.UpdateFile). */
const val UPDATES = "update"
const val UPDATE_FILE = "hedioum.apk"

/** The Go library; see cmd/hedioum-android. Lives in the :vpn process only. */
object Core {
    init {
        System.loadLibrary("hedioum")
    }

    /** Updates wait in the folder [updates]; see install_update in MainActivity. */
    @JvmStatic external fun start(dir: String, key: ByteArray, updates: String): String
    @JvmStatic external fun request(json: String): String
    @JvmStatic external fun network(json: String)
    @JvmStatic external fun next(): String
    @JvmStatic external fun answer(fd: Int)
    @JvmStatic external fun about(text: String)
}
