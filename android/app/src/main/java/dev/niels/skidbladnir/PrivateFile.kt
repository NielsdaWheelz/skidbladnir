package dev.niels.skidbladnir

import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.io.OutputStream
import java.nio.channels.FileChannel
import java.nio.file.Files
import java.nio.file.NoSuchFileException
import java.nio.file.StandardCopyOption.ATOMIC_MOVE

/** A synced, atomic replacement in the existing Android private file layout. Callers serialize access. */
internal class PrivateFile(file: File) {
    private val target = file.toPath()
    private val directory = target.parent!!
    private val stage = target.resolveSibling("${target.fileName}.new")

    fun read(limit: Int? = null): ByteArray? {
        val selected = try { Files.newInputStream(target) } catch (_: NoSuchFileException) { return null }
        return selected.use { input ->
            // A previous replacement may have reached rename and lost its directory-sync confirmation.
            FileChannel.open(directory).use { it.force(true) }
            stage.toFile().delete() // Discard a stopped writer’s unpublished bytes when permitted.
            if (limit == null) input.readBytes() else input.readNBytes(limit)
        }
    }

    fun write(bytes: ByteArray) = write { it.write(bytes) }

    fun write(contents: (OutputStream) -> Unit) {
        Files.createDirectories(directory)
        if (Files.notExists(target)) {
            // A first write also publishes the containing directory, including after an interrupted mkdir.
            FileChannel.open(directory.parent).use { it.force(true) }
        }
        FileChannel.open(directory).use { parent ->
            try {
                FileOutputStream(stage.toFile()).use { stream ->
                    contents(stream)
                    stream.fd.sync()
                }
                Files.move(stage, target, ATOMIC_MOVE)
            } catch (failure: IOException) {
                stage.toFile().delete()
                throw failure
            }
            try { parent.force(true) } catch (failure: IOException) {
                throw IOException("could not confirm private file commit", failure)
            }
        }
    }
}
