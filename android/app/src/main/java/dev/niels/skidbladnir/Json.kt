package dev.niels.skidbladnir

import kotlinx.serialization.json.Json

/** The shared default ignores unknown fields and omits nulls when encoding. */
internal val productJson = Json { ignoreUnknownKeys = true; explicitNulls = false }
