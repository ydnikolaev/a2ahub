/// What macOS says about the app's login item. The raw values are the
/// `login_item` words of the companion's JSON.
public enum LoginItemState: String, CaseIterable, Equatable {
    case enabled
    case notRegistered = "not-registered"
    case requiresApproval = "approval-required"
    case notFound = "not-found"
    case unknown

    /// Whether an explicit install registers the item. macOS answers
    /// `.notFound`, not `.notRegistered`, for an app it has never registered.
    /// `.enabled` and `.requiresApproval` are the person's own choice.
    public var needsRegistration: Bool {
        switch self {
        case .notRegistered, .notFound:
            return true
        case .enabled, .requiresApproval, .unknown:
            return false
        }
    }

    /// Whether an uninstall has a registration to remove.
    public var needsUnregistration: Bool {
        switch self {
        case .enabled, .requiresApproval:
            return true
        case .notRegistered, .notFound, .unknown:
            return false
        }
    }
}
