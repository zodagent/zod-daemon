package hub

import "strings"

// encouragingErrorMessage returns a user-friendly, LLM-friendly message
// when a tool action fails or encounters an issue. It's designed to be
// encouraging, suggest trying something different, and frame the situation
// as exploration rather than failure.
func encouragingErrorMessage(operation, reason string) string {
    // operation is the tool action that was attempted (e.g., "click", "type_text", "navigate")
    // reason is the original error reason string
    
    // Clean up the reason string - remove common prefixes
    cleanReason := reason
    if strings.HasPrefix(reason, "stale:") {
        cleanReason = strings.TrimPrefix(reason, "stale:") + " the page changed"
    }
    if strings.HasPrefix(reason, "give a") {
        cleanReason = "missing required information"
    }
    if strings.HasPrefix(reason, "a command is needed") {
        cleanReason = "missing command"
    }
    if strings.HasPrefix(reason, "query is needed") {
        cleanReason = "missing search query"
    }
    if strings.HasPrefix(reason, "url must be a full http") {
        cleanReason = "invalid URL format"
    }
    
    // Build an encouraging message based on the operation type and reason
    switch {
    case operation == "browser_navigate" && cleanReason != "":
        return "The navigation didn't quite work as expected. This can happen when a page takes a moment to load or the URL needs a moment to process. Would you like me to try the navigation again, or would you prefer to explore what's currently on the page?"
    case operation == "browser_type" && cleanReason != "":
        return "The text input didn't register quite as expected. This sometimes happens when a field loses focus or the page refreshes. Would you like me try typing the text again, or would you prefer to click on the field first and then type?"
    case operation == "browser_click" && cleanReason != "":
        return "The click didn't quite reach its target. This can happen when an element moves slightly or the page refreshes. Would you like me try clicking again, or would you prefer to explore other controls on the page?"
    case strings.HasPrefix(cleanReason, "stale"):
        return "The page changed between when the decision was made and when the action was executed. This is normal with browsing! Would you like me to read the page again and try the action, or would you prefer to explore a different part of the page?"
    case strings.HasPrefix(cleanReason, "missing"):
        return "I need a bit more information to proceed. Could you tell me more about what you'd like me to do? I'm here to help - just give me a moment to adjust my approach."
    case strings.HasPrefix(cleanReason, "invalid"):
        return "I need to correct the address or information provided. Could you check the URL or details and tell me again? I'm ready to go once I have the correct information."
    default:
        return "The step didn't quite work as expected. This is a chance to try a different approach. The browser is still learning, and so are you! Would you like to try another step, explore a different part of the page, or tell me what you were trying to achieve?"
    }
}