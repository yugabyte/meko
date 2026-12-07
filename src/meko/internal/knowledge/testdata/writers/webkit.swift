import AppKit
import WebKit
let args = CommandLine.arguments
class Loader: NSObject, WKNavigationDelegate {
    func webView(_ w: WKWebView, didFinish _: WKNavigation!) {
        w.createPDF(configuration: WKPDFConfiguration()) { r in
            if case .success(let d) = r { try! d.write(to: URL(fileURLWithPath: args[2])) }
            exit(0)
        }
    }
}
let app = NSApplication.shared
let view = WKWebView(frame: NSRect(x: 0, y: 0, width: 816, height: 1056))
let loader = Loader()
view.navigationDelegate = loader
let url = URL(fileURLWithPath: args[1])
view.loadFileURL(url, allowingReadAccessTo: url.deletingLastPathComponent())
app.run()
