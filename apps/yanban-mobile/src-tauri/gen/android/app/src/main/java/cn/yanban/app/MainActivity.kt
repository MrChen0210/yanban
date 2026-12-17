package cn.yanban.app

import android.os.Bundle
import android.webkit.WebView
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat

class MainActivity : TauriActivity() {
  override fun onCreate(savedInstanceState: Bundle?) {
    super.onCreate(savedInstanceState)
  }

  /**
   * Android 15 edge-to-edge keeps the window full height when the IME opens, so
   * `adjustResize` alone no longer shrinks the WebView. Apply the IME inset as
   * bottom padding; the web layer then keeps the composer above the keyboard.
   */
  override fun onWebViewCreate(webView: WebView) {
    ViewCompat.setOnApplyWindowInsetsListener(webView) { view, insets ->
      val ime = insets.getInsets(WindowInsetsCompat.Type.ime()).bottom
      view.setPadding(view.paddingLeft, view.paddingTop, view.paddingRight, ime)
      insets
    }
    webView.requestApplyInsets()
  }
}