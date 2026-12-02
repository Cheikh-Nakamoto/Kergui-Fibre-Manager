package org.kergui.core

import android.content.Context
import android.util.Log
import org.kergui.mobilecore.Core
import org.kergui.mobilecore.Logger
import org.kergui.mobilecore.Mobilecore
import org.kergui.mobilecore.Response
import java.io.File
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

// One Go core per process, shared by the JS module and the watch service. It
// owns the SQLite file and the router session.
//
// The box keeps a single admin session and guards each data page with the
// view loaded just before it, so two requests running at once (the screen
// refreshing while the service polls) knock each other out with
// SessionTimeout. The Go core lets one call at a time reach the box itself
// (Core.Request, mobilecore/relayrun.go ioLock), first come first served,
// relay included: requests do not take ioLock here. Taken here too, it hid
// the wait from the core: a read queued behind one that found the box gone
// no longer answered at once (#136) but dialled the gone box for its 3 s,
// one after the other, and leaving home waited 8 to 25 s for them (#143
// exit, 0.3.2 on 2026-12-01). ioLock still keeps a reconfiguration whole.
object CoreHolder {
  const val TAG = "KerguiCore"

  private val openLock = Any()
  private val ioLock = ReentrantLock(true)

  @Volatile private var shared: Core? = null

  // Router the core currently points at, so the service does not rebuild the
  // handler (and drop the session) on every start.
  @Volatile private var configured: String? = null

  val logger = object : Logger {
    override fun log(level: String, message: String) {
      when (level) {
        "error" -> Log.e(TAG, message)
        "warn" -> Log.w(TAG, message)
        "info" -> Log.i(TAG, message)
        else -> Log.d(TAG, message)
      }
    }
  }

  fun current(): Core? = shared

  fun open(ctx: Context, vaultKey: String): Core =
    synchronized(openLock) {
      shared ?: Mobilecore.open(File(ctx.noBackupFilesDir, "kergui").absolutePath, vaultKey, logger).also { shared = it }
    }

  fun configure(core: Core, routerUrl: String, adapterId: String, pin: String) {
    ioLock.withLock {
      core.configure(routerUrl, adapterId, pin)
      configured = "$routerUrl|$adapterId|$pin"
    }
  }

  fun configureIfNeeded(core: Core, routerUrl: String, pin: String) {
    if (configured != "$routerUrl||$pin") configure(core, routerUrl, "", pin)
  }

  /**
   * A relay phone that never went through the connection screen: the core
   * finds the box by the pin the owner signed, and points at it.
   */
  fun findBoxForRelay(core: Core, candidates: String): String =
    ioLock.withLock {
      configured = null
      core.relayFindBox(candidates)
    }

  /** Points at something else (demo), so the next service start configures again. */
  fun forgetConfiguration() {
    configured = null
  }

  fun request(core: Core, method: String, path: String, body: String): Response = core.request(method, path, body)

  fun note(level: String, message: String) {
    val c = shared
    if (c != null) c.note(level, message) else logger.log(level, message)
  }
}
