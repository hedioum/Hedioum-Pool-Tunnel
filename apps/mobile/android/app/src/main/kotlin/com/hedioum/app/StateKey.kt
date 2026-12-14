package com.hedioum.app

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.security.KeyStore
import java.security.SecureRandom
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** The key of the saved servers, itself sealed by a key that never leaves the phone's keystore. */
object StateKey {
    private const val ALIAS = "state"
    private const val MODE = "AES/GCM/NoPadding"

    fun get(context: Context): ByteArray {
        val prefs = context.getSharedPreferences("key", Context.MODE_PRIVATE)
        prefs.getString("sealed", null)?.let { saved ->
            runCatching {
                val b = Base64.decode(saved, Base64.NO_WRAP)
                val c = Cipher.getInstance(MODE)
                c.init(Cipher.DECRYPT_MODE, master(), GCMParameterSpec(128, b, 0, 12))
                return c.doFinal(b, 12, b.size - 12)
            }
        }
        val key = ByteArray(32).also { SecureRandom().nextBytes(it) }
        val c = Cipher.getInstance(MODE)
        c.init(Cipher.ENCRYPT_MODE, master())
        prefs.edit().putString("sealed", Base64.encodeToString(c.iv + c.doFinal(key), Base64.NO_WRAP)).commit()
        return key
    }

    private fun master(): SecretKey {
        val ks = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (ks.getKey(ALIAS, null) as? SecretKey)?.let { return it }
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore").run {
            init(
                KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                    .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                    .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                    .build()
            )
            generateKey()
        }
    }
}
