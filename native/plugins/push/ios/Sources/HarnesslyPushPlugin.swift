// Push of the Harnessly iOS app (HRN-1903).
//
// token:  asks the person for notifications, registers with Apple's push service and answers { env, token } (null when
//         notifications are refused or the registration failed). The page saves it on its server; the server's machine
//         sends through the hub, which holds the developer account's key.
// opened: the notification a tap opened, once: { tabId, workspaceId?, machine?, kind? } or null. The plugin keeps it
//         until the page asks, so a tap that launched the app is not lost before the page has loaded, and tells the
//         page of a new one with the window event `harnessly:push-open` (bridge.js turns both into `push.open`).
//
// The app's delegate is tao's: the two callbacks of the registration are added to its class at load. The notification
// center's delegate is this plugin; taps and presentation of local notifications (tauri-plugin-notification) go on to
// the delegate it replaced.

import ObjectiveC
import SwiftRs
import Tauri
import UIKit
import UserNotifications
import WebKit

class HarnesslyPushPlugin: Plugin, UNUserNotificationCenterDelegate {
  static weak var shared: HarnesslyPushPlugin?

  private weak var webview: WKWebView?
  private weak var previous: UNUserNotificationCenterDelegate?
  private var waiting: [Invoke] = []
  private var pending: [String: String]?
  private let lock = NSLock()

  override func load(webview: WKWebView) {
    self.webview = webview
    HarnesslyPushPlugin.shared = self
    let center = UNUserNotificationCenter.current()
    if center.delegate !== self {
      previous = center.delegate
      center.delegate = self
    }
    AppDelegateHook.install()
  }

  // MARK: commands

  @objc public func token(_ invoke: Invoke) {
    UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge]) { granted, _ in
      guard granted else {
        invoke.resolve()
        return
      }
      DispatchQueue.main.async {
        self.lock.lock()
        self.waiting.append(invoke)
        self.lock.unlock()
        UIApplication.shared.registerForRemoteNotifications()
      }
    }
  }

  @objc public func opened(_ invoke: Invoke) {
    lock.lock()
    let open = pending
    pending = nil
    lock.unlock()
    if let open = open {
      invoke.resolve(open)
    } else {
      invoke.resolve()
    }
  }

  // MARK: registration (called by the app delegate's added methods)

  func registered(_ deviceToken: Data) {
    let hex = deviceToken.map { String(format: "%02x", $0) }.joined()
    answer(["env": HarnesslyPushPlugin.environment, "token": hex])
  }

  func failed(_ error: Error) {
    NSLog("[harnessly-push] registration failed: \(error.localizedDescription)")
    answer(nil)
  }

  private func answer(_ value: [String: String]?) {
    lock.lock()
    let all = waiting
    waiting = []
    lock.unlock()
    for invoke in all {
      if let value = value { invoke.resolve(value) } else { invoke.resolve() }
    }
  }

  /// Apple's service the token belongs to: a build with a development profile (Xcode, the simulator) registers with the
  /// sandbox; TestFlight and App Store builds carry no profile and use production.
  static var environment: String {
    guard let url = Bundle.main.url(forResource: "embedded", withExtension: "mobileprovision"),
          let data = try? Data(contentsOf: url),
          let text = String(data: data, encoding: .isoLatin1)
    else { return "production" }
    let development = text.range(
      of: "<key>aps-environment</key>\\s*<string>development</string>", options: .regularExpression)
    return development != nil ? "sandbox" : "production"
  }

  // MARK: notification center

  private static func isRemote(_ notification: UNNotification) -> Bool {
    notification.request.trigger is UNPushNotificationTrigger
  }

  func userNotificationCenter(
    _ center: UNUserNotificationCenter, willPresent notification: UNNotification,
    withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
  ) {
    guard HarnesslyPushPlugin.isRemote(notification) else {
      if let previous = previous,
         previous.responds(to: #selector(UNUserNotificationCenterDelegate.userNotificationCenter(_:willPresent:withCompletionHandler:)))
      {
        previous.userNotificationCenter?(center, willPresent: notification, withCompletionHandler: completionHandler)
      } else {
        completionHandler([])
      }
      return
    }
    // The server holds back push for a device it sees looking; what still comes is shown as a banner.
    completionHandler([.banner, .list, .sound])
  }

  func userNotificationCenter(
    _ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
    withCompletionHandler completionHandler: @escaping () -> Void
  ) {
    guard HarnesslyPushPlugin.isRemote(response.notification) else {
      if let previous = previous,
         previous.responds(to: #selector(UNUserNotificationCenterDelegate.userNotificationCenter(_:didReceive:withCompletionHandler:)))
      {
        previous.userNotificationCenter?(center, didReceive: response, withCompletionHandler: completionHandler)
      } else {
        completionHandler()
      }
      return
    }
    let info = response.notification.request.content.userInfo
    var open: [String: String] = [:]
    for key in ["tabId", "workspaceId", "machine", "kind"] {
      if let value = info[key] as? String, !value.isEmpty { open[key] = value }
    }
    if open["tabId"] != nil {
      lock.lock()
      pending = open
      lock.unlock()
      DispatchQueue.main.async {
        self.webview?.evaluateJavaScript(
          "window.dispatchEvent(new CustomEvent('harnessly:push-open'))", completionHandler: nil)
      }
    }
    completionHandler()
  }
}

/// Adds the push registration callbacks to the class of the app's delegate (tao's), which does not have them.
enum AppDelegateHook {
  private static var installed = false

  static func install() {
    guard !installed, let delegate = UIApplication.shared.delegate else { return }
    installed = true
    let cls: AnyClass = type(of: delegate)

    let didRegister: @convention(block) (AnyObject, UIApplication, Data) -> Void = { _, _, token in
      HarnesslyPushPlugin.shared?.registered(token)
    }
    add(
      cls, #selector(UIApplicationDelegate.application(_:didRegisterForRemoteNotificationsWithDeviceToken:)),
      imp_implementationWithBlock(didRegister))

    let didFail: @convention(block) (AnyObject, UIApplication, NSError) -> Void = { _, _, error in
      HarnesslyPushPlugin.shared?.failed(error)
    }
    add(
      cls, #selector(UIApplicationDelegate.application(_:didFailToRegisterForRemoteNotificationsWithError:)),
      imp_implementationWithBlock(didFail))
  }

  private static func add(_ cls: AnyClass, _ selector: Selector, _ imp: IMP) {
    if !class_addMethod(cls, selector, imp, "v@:@@") {
      NSLog("[harnessly-push] the app delegate already has \(NSStringFromSelector(selector)); push stays off")
    }
  }
}

@_cdecl("init_plugin_harnessly_push")
func initPlugin() -> Plugin {
  return HarnesslyPushPlugin()
}
