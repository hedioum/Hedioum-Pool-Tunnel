package com.hedioum.app

import android.content.Context
import android.content.res.Configuration
import java.util.Locale

/**
 * The language chosen in the window, for the notification and the quick tile. They run in
 * the tunnel's process, which does not see the window's preferences change, so the choice
 * is also kept in a file of its own.
 */
object Lang {
    private fun file(context: Context) = context.noBackupFilesDir.resolve("language")

    fun save(context: Context, language: String) {
        if (language == "fa" || language == "en") runCatching { file(context).writeText(language) }
    }

    /** The context with the chosen language; the system's while none was chosen. */
    fun wrap(context: Context): Context {
        val language = runCatching { file(context).readText().trim() }.getOrNull()
        if (language != "fa" && language != "en") return context
        val config = Configuration(context.resources.configuration)
        config.setLocale(Locale.forLanguageTag(language))
        return context.createConfigurationContext(config)
    }
}
