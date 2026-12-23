import Testing
@testable import A2ANotifierCore

@Test(arguments: [
    (LoginItemState.enabled, "enabled", false, true),
    (.notRegistered, "not-registered", true, false),
    (.requiresApproval, "approval-required", false, true),
    (.notFound, "not-found", true, false),
    (.unknown, "unknown", false, false),
])
func loginItemDecidesInstallAndUninstall(
    state: LoginItemState,
    word: String,
    registers: Bool,
    unregisters: Bool
) {
    #expect(state.rawValue == word)
    #expect(state.needsRegistration == registers)
    #expect(state.needsUnregistration == unregisters)
}

@Test func loginItemTableCoversEveryState() {
    #expect(LoginItemState.allCases.count == 5)
}
