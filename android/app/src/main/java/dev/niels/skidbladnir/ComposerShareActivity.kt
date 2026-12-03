package dev.niels.skidbladnir

import android.app.AlertDialog
import android.content.Intent
import android.os.Bundle
import android.widget.ProgressBar
import android.widget.Toast
import androidx.activity.ComponentActivity
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import java.io.IOException

internal const val SHOW_COMPOSER_INBOX = "dev.niels.skidbladnir.SHOW_COMPOSER_INBOX"

/** The receiving activity owns one Android grant until this delivery has a durable inbox entry. */
class ComposerShareActivity : ComponentActivity() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private lateinit var id: String
    private var retry: AlertDialog? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        id = savedInstanceState?.getString("receivingShare") ?: reviewId()
        setContentView(ProgressBar(this).apply { contentDescription = "Saving shared content" })
        receive()
    }

    private fun receive() {
        scope.launch {
            try {
                ComposerShares(applicationContext).receive(intent, id)
                startActivity(Intent(this@ComposerShareActivity, MainActivity::class.java)
                    .setAction(SHOW_COMPOSER_INBOX)
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT or Intent.FLAG_ACTIVITY_SINGLE_TOP))
                finish()
            } catch (failure: ReviewCallFailure) {
                Toast.makeText(this@ComposerShareActivity, failure.message, Toast.LENGTH_LONG).show()
                finish()
            } catch (failure: IOException) {
                retry = AlertDialog.Builder(this@ComposerShareActivity)
                    .setMessage("Could not save the shared content on this device.")
                    .setPositiveButton("Retry") { _, _ -> receive() }
                    .setNegativeButton("Cancel") { _, _ -> finish() }
                    .setOnCancelListener { finish() }
                    .show()
            } catch (_: IllegalArgumentException) {
                Toast.makeText(this@ComposerShareActivity, "Invalid shared content", Toast.LENGTH_LONG).show()
                finish()
            }
        }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putString("receivingShare", id)
        super.onSaveInstanceState(outState)
    }

    override fun onDestroy() {
        scope.cancel()
        retry?.dismiss()
        super.onDestroy()
    }
}
