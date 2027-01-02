package hub

import "strings"

// encouragingErrorGuide provides LLM-friendly error guidance for all MCP tools.
// Each function returns a message that:
// 1. States what happened in simple terms
// 2. Explains why it's not working
// 3. Suggests thinking outside the box
// 4. Provides a path forward for the LLM to try something else

// All messages are designed to be parsed by the LLM and acted upon.
// They avoid technical jargon and frame issues as exploration opportunities.

// ── browser tools ────────────────────────────────────────────────────────

// browser_navigate_error guides the LLM when navigation fails.
func BrowserNavigateError(reason string) string {
	switch {
	case reason == "":
		return "No URL was provided for navigation. Please specify a valid address or URL to navigate to. The browser needs a destination to travel to."
	case strings.Contains(reason, "dead end") || strings.Contains(reason, "cannot be done"):
		return "The browser action didn't complete as expected. This often happens when a page takes extra time to load or the URL redirect chain is complex. Try: navigating to the URL again, or exploring the current page content and finding links to your destination."
	case strings.Contains(reason, "stale"):
		return "The page changed between when the decision was made and when the action was executed. This is normal with browsing! Try: reading the page again with a fresh snapshot, then choosing a new action based on the updated page state."
	default:
		return "The navigation didn't quite work as expected. This is a chance to try a different approach. The browser is still learning, and so are you! Would you like to navigate to a different URL, or explore what's on the current page to find your destination?"
	}
}

// browser_snapshot_error guides the LLM when page reading fails.
func BrowserSnapshotError(reason string) string {
	switch {
	case reason == "":
		return "Unable to read the page content. The page may still be loading or may have complex structure. Try: waiting a moment and reading again, or exploring the page with a different snapshot approach."
	case strings.Contains(reason, "stale"):
		return "The page snapshot is outdated from the decision moment. The page likely changed between decision and execution. Try: reading the page again fresh, then choosing a new action based on the new state."
	case strings.Contains(reason, "cannot be read"):
		return "The page content could not be extracted. This sometimes happens with complex page structures. Try: using a different reading approach, scrolling down, or exploring specific elements rather than the whole page."
	default:
		return "The page could not be read as expected. This is a chance to try a different reading approach. Consider: focusing on specific elements, scrolling the page, or trying a fresh snapshot after a brief wait."
	}
}

// browser_ultra_act_error guides the LLM when an action fails.
func BrowserUltraActError(reason string) string {
	switch {
	case reason == "":
		return "The browser action did not complete as expected. The action may have been executed but the page state changed, or the target element was not found. Try: reading the page again and choosing a new action based on the updated state."
	case strings.Contains(reason, "stale"):
		return "The action targeted an element that is no longer valid. The page likely re-rendered between decision and execution. Try: reading the page fresh, identifying the element by its visible text/label, and choosing the action again."
	case strings.Contains(reason, "element is gone"):
		return "The targeted element is no longer present on the page. The page may have refreshed or elements may have moved. Try: exploring the page to find the element by its visible label or function, then acting on it."
	default:
		return "The action did not complete as expected. This is a chance to try a different approach. The browser is still learning, and so are you! Would you like to read the page again, choose a different action, or explore another part of the page?"
	}
}

// browser_find_error guides the LLM when text search fails.
func BrowserFindError(reason string) string {
	switch {
	case reason == "":
		return "Could not find the requested text on the page. The text may be in a different location, have different formatting, or be hidden. Try: searching for partial text, looking for related labels, or exploring the page structure."
	case strings.Contains(reason, "not found"):
		return "The specified text was not found on the page. Try: searching for a partial match, looking for related labels or buttons, or exploring the page's main content area."
	default:
		return "The requested text could not be located. This is a chance to try a different search approach. Consider: searching for partial text, looking for related labels or functions, or exploring different page regions."
	}
}

// browser_wait_for_error guides the LLM when wait fails.
func BrowserWaitForError(reason string) string {
	switch {
	case reason == "":
		return "The wait condition was not met within the timeout. The page may still be loading or the expected text may not appear. Try: waiting a moment longer, or choosing a different wait condition based on what you see."
	case strings.Contains(reason, "textGone"):
		return "The system was waiting for text to disappear, but it persisted. Try: waiting for a different condition, or exploring why the text is persisting and choosing a new action."
	case strings.Contains(reason, "textPresent"):
		return "The system was waiting for text to appear, but it did not appear within the timeout. Try: waiting a moment longer, or choosing a different condition based on what you see on the page."
	default:
		return "The wait condition was not met. This is a chance to try a different waiting approach. Consider: what else is happening on the page? What state are you truly trying to achieve?"
	}
}

// browser_hover_error guides the LLM when hover fails.
func BrowserHoverError(reason string) string {
	switch {
	case reason == "":
		return "The hover action did not register as expected. The element may have moved or the focus was elsewhere. Try: clicking the element directly, or exploring other interactions on the page."
	case strings.Contains(reason, "not found"):
		return "The target element for hover was not found. The page structure may have changed. Try: exploring the page to find the element by its visible label, then interacting with it."
	default:
		return "The hover action did not complete as expected. This is a chance to try a different approach. The browser is still learning, and so are you! Would you like to click the element directly, or explore other interactions on the page?"
	}
}

// browser_fill_error guides the LLM when fill fails.
func BrowserFillError(reason string) string {
	switch {
	case reason == "":
		return "The field fill did not complete as expected. The field may have lost focus, changed, or the value may have been rejected. Try: re-reading the page, identifying the field by its visible label, and filling it again."
	case strings.Contains(reason, "stale"):
		return "The field state became outdated between decision and execution. The page likely re-rendered. Try: re-reading the page fresh, identifying the field by its visible label, and filling it again."
	default:
		return "The field fill did not complete as expected. This is a chance to try a different approach. The browser is still learning, and so are you! Would you like to re-read the page and fill the field again, or explore other fields on the page?"
	}
}

// ── desktop tools ────────────────────────────────────────────────────────

// computer_click_error guides the LLM when computer click fails.
func ComputerClickError(reason string) string {
	switch {
	case reason == "":
		return "The mouse click did not register as expected. The target may have moved or the focus was elsewhere. Try: moving the pointer to the element and clicking, or using a different click approach."
	case strings.Contains(reason, "command"):
		return "I need a command to execute on the computer. Please tell me what command you would like me to run."
	default:
		return "The click did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to try clicking the element again, or explore other interactions on the desktop?"
	}
}

// computer_type_error guides the LLM when computer type fails.
func ComputerTypeError(reason string) string {
	switch {
	case reason == "":
		return "The text input did not register as expected. The field may have lost focus or the text may have been rejected. Try: clicking the field first, then typing, or using a different text input approach."
	case strings.Contains(reason, "command"):
		return "I need a command to type. Please tell me what text you would like me to type and where."
	default:
		return "The text input did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to click the field first and then type, or try a different text input approach?"
	}
}

// computer_screenshot_error guides the LLM when screenshot fails.
func ComputerScreenshotError(reason string) string {
	switch {
	case reason == "":
		return "The screen capture did not produce an image. This sometimes happens when the display changes or the capture area is invalid. Try: capturing the screen again, or specifying a different region or format."
	default:
		return "The screen capture did not produce the expected result. This is a chance to try a different approach. The desktop environment is still learning! Would you like to capture the screen again, or specify different capture parameters?"
	}
}

// fs_list_error guides the LLM when file list fails.
func FsListError(reason string) string {
	switch {
	case reason == "":
		return "Could not list the folder contents. The path may be invalid, access may be denied, or the folder may be empty. Try: specifying a different path, or checking access permissions."
	case strings.Contains(reason, "path"):
		return "The specified path could not be accessed. Please check the path is correct and you have permission to read it. Try: specifying an absolute path or a relative path from your home folder."
	default:
		return "Could not list the folder contents. This is a chance to try a different path or approach. Check the path specification and permissions, or explore a different folder location."
	}
}

// fs_stat_error guides the LLM when file stat fails.
func FsStatError(reason string) string {
	switch {
	case reason == "":
		return "Could not determine file/folder properties. The path may be invalid or access may be denied. Try: checking the path and your access permissions."
	case strings.Contains(reason, "path"):
		return "The path could not be accessed. Please verify the path is correct and you have read permissions. Try: using an absolute path or checking your folder access."
	default:
		return "Could not determine file properties. This is a chance to verify the path and your access permissions, or explore a different file or folder."
	}
}

// web_search_error guides the LLM when web search fails.
func WebSearchError(reason string) string {
	switch {
	case reason == "":
		return "The web search did not return results. The query may be too specific, the search engine may be temporarily unavailable, or the terms may not match. Try: rephrasing your query, using different terms, or trying a broader search."
	case strings.Contains(reason, "query"):
		return "The search query could not be processed. Please provide a valid search query. Try: rephrasing your query with different terms or a broader scope."
	default:
		return "The web search did not return the expected results. This is a chance to try a different search approach. Rephrase your query, use different terms, or try a broader search scope."
	}
}

// web_fetch_error guides the LLM when web fetch fails.
func WebFetchError(reason string) string {
	switch {
	case reason == "":
		return "Could not fetch the web page. The URL may be invalid, the page may be temporarily unavailable, or there may be a network issue. Try: checking the URL, waiting a moment, and fetching again."
	case strings.Contains(reason, "url"):
		return "The URL could not be fetched. Please verify the URL is correct and starts with http:// or https://. Try: checking the URL format and waiting a moment before fetching again."
	default:
		return "Could not fetch the web page. This is a chance to verify the URL and try again, or search for the information you need using the web search tool."
	}
}