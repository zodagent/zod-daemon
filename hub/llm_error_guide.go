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
		return "The page snapshot is outdated from the decision moment. The page likely changed between decision and execution. Try: reading the page again fresh, then choosing a new action based on the updated page state."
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

// browser_status_error guides the LLM when browser status check fails.
func BrowserStatusError(reason string) string {
	switch {
	case reason == "":
		return "Could not check browser status. The extension may not be connected or the browser may have crashed. Try: ensuring the browser extension is running and connected, then checking status again."
	case strings.Contains(reason, "not connected") || strings.Contains(reason, "disconnected"):
		return "The browser extension is not connected. Please ensure the Chrome extension is running and try again. The daemon will re-establish the connection automatically."
	case strings.Contains(reason, "page not found"):
		return "The requested page could not be found in the browser. The page may have been closed or navigated away. Try: navigating to the URL again and checking the current page state."
	default:
		return "The browser status check did not complete as expected. This is a chance to try again or explore the browser connection. Would you like to check the connection status or try a different browsing action?"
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

// computer_act_error guides the LLM when computer act fails.
func ComputerActError(reason string) string {
	switch {
	case reason == "":
		return "The computer action could not be completed. The goal may be not achievable from the current state, or the required tool step is missing. Try: breaking the goal into smaller steps, or checking what actions are available on the desktop."
	case strings.Contains(reason, "goal") || strings.Contains(reason, "cannot be done"):
		return "The decision model judges the goal cannot be done from the current state. Try: rephrasing the goal into smaller, achievable steps, or exploring what the desktop can do right now."
	default:
		return "The computer action did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to try a different goal, or explore what actions are available?"
	}
}

// computer_batch_error guides the LLM when computer batch fails.
func ComputerBatchError(reason string) string {
	switch {
	case reason == "":
		return "The batch computer action did not complete. The steps may be missing invalid operations, or the desktop may not support the requested sequence. Try: ensuring each step has a valid operation (a tool's name) and correct arguments, then running the batch again."
	case strings.Contains(reason, "step needs an op"):
		return "A step in the batch is missing an operation (a tool's name). Please ensure every step includes a valid tool name and its arguments, then run the batch again."
	default:
		return "The batch computer action did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to review the steps and try again with valid operations?"
	}
}

// computer_drag_error guides the LLM when computer drag fails.
func ComputerDragError(reason string) string {
	switch {
	case reason == "":
		return "The drag and drop action did not complete as expected. The target may have moved or the focus was elsewhere. Try: moving the pointer to the element and dragging again, or using a different drag approach."
	case strings.Contains(reason, "element") || strings.Contains(reason, "not found"):
		return "The drag target element was not found. The page structure may have changed. Try: exploring the page to find the element by its visible label, then dragging it again."
	default:
		return "The drag and drop did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to try dragging the element again, or explore other interactions on the desktop?"
	}
}

// computer_key_error guides the LLM when computer key fails.
func ComputerKeyError(reason string) string {
	switch {
	case reason == "":
		return "The key press did not register as expected. The field may have lost focus or the key may not be supported. Try: clicking the field first, then pressing the key, or using a different key combination."
	case strings.Contains(reason, "command"):
		return "I need a command for the key press. Please tell me which key or key combination you would like me to press."
	default:
		return "The key press did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to try pressing the key again, or use a different key combination?"
	}
}

// computer_mouse_error guides the LLM when computer mouse fails.
func ComputerMouseError(reason string) string {
	switch {
	case reason == "":
		return "The mouse action did not register as expected. The target may have moved or the focus was elsewhere. Try: moving the pointer to the element and clicking, or using a different mouse approach."
	case strings.Contains(reason, "action is down or up"):
		return "The mouse action needs to specify 'down' or 'up'. Please specify the action type and try again."
	default:
		return "The mouse action did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to try the mouse action again, or explore other interactions on the desktop?"
	}
}

// computer_move_error guides the LLM when computer move fails.
func ComputerMoveError(reason string) string {
	switch {
	case reason == "":
		return "The pointer move did not register as expected. The target may have moved or the focus was elsewhere. Try: moving the pointer to the element and ensuring it's in view, then moving again."
	default:
		return "The pointer move did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to try moving the pointer again, or explore other interactions on the desktop?"
	}
}

// computer_pick_file_error guides the LLM when computer pick file fails.
func ComputerPickFileError(reason string) string {
	switch {
	case reason == "":
		return "Could not pick the file. A path is needed to select the file from the native dialog. Please provide a valid file path and try again."
	case strings.Contains(reason, "path"):
		return "The path could not be accessed. Please verify the path is correct and you have permission to access the file. Try: using an absolute path or checking your folder access."
	default:
		return "Could not pick the file. This is a chance to try a different path or approach. Check the path specification and your permissions, or explore selecting a different file."
	}
}

// computer_screen_size_error guides the LLM when screen size check fails.
func ComputerScreenSizeError(reason string) string {
	switch {
	case reason == "":
		return "Could not determine the screen size. The display may have changed or the capture area is invalid. Try: capturing the screen again, or specifying different capture parameters."
	default:
		return "The screen size check did not complete as expected. This is a chance to try a different approach. The desktop environment is still learning! Would you like to capture the screen again, or specify different capture parameters?"
	}
}

// computer_wait_error guides the LLM when computer wait fails.
func ComputerWaitError(reason string) string {
	switch {
	case reason == "":
		return "The wait did not complete as expected. The action may still be processing or the timeout may be too short. Try: waiting a moment longer, or checking if the action has completed."
	case strings.Contains(reason, "waited"):
		return "The wait completed but may not have achieved the desired result. Try: checking the current state and choosing a new action based on what you see."
	default:
		return "The computer wait did not complete as expected. This is a chance to try a different waiting approach. Consider: what state are you trying to achieve, and would you like to try again?"
	}
}

// computer_scroll_error guides the LLM when computer scroll fails.
func ComputerScrollError(reason string) string {
	switch {
	case reason == "":
		return "The scroll action did not complete as expected. The page may have already been scrolled or the target may be out of view. Try: scrolling again, or ensuring the target element is in view."
	default:
		return "The scroll action did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to scroll again, or explore other interactions on the desktop?"
	}
}

// computer_windows_error guides the LLM when computer windows check fails.
func ComputerWindowsError(reason string) string {
	switch {
	case reason == "":
		return "Could not list the windows. The window manager may not be available or the display may have changed. Try: ensuring the display is available and trying again."
	case strings.Contains(reason, "no windows"):
		return "No windows were found. The display may be in an unexpected state. Try: checking your display setup and trying again."
	default:
		return "The computer windows check did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to try again or explore the window setup?"
	}
}

// computer_focus_error guides the LLM when computer focus fails.
func ComputerFocusError(reason string) string {
	switch {
	case reason == "":
		return "Could not focus the window. The window title, app, or ID may be needed. Try: providing a window title or app name, and ensuring the window is available."
	case strings.Contains(reason, "title, app or id is needed"):
		return "A title, app, or ID is needed to focus the window. Please provide one of these and try again."
	default:
		return "The computer focus did not complete as expected. This is a chance to try a different approach. The desktop is still learning, and so are you! Would you like to try focusing the window again, or provide a different window identifier?"
	}
}

// ── shell tools ──────────────────────────────────────────────────────────

// shell_run_error guides the LLM when shell run fails.
func ShellRunError(reason string) string {
	switch {
	case reason == "":
		return "The command did not complete as expected. The command may have failed, timed out, or produced an error. Try: checking the command for typos, ensuring it's valid for your shell, and running it again."
	case strings.Contains(reason, "command not found"):
		return "The command was not found. Please check the command name and path, and ensure it's available in your shell. Try: using an absolute path or installing the required tool."
	case strings.Contains(reason, "permission denied"):
		return "Permission denied for the command. Please check your user permissions and try running with appropriate privileges, or use a command you have access to."
	default:
		return "The shell command did not complete as expected. This is a chance to try a different command or approach. The shell is still learning, and so are you! Would you like to try the command again with adjustments?"
	}
}

// shell_start_error guides the LLM when shell start fails.
func ShellStartError(reason string) string {
	switch {
	case reason == "":
		return "Could not start the shell command. The command may be invalid, the shell may not be available, or there may be a system limitation. Try: checking the command and ensuring the shell is available, then trying again."
	case strings.Contains(reason, "command not found"):
		return "The command was not found. Please check the command name and path, and ensure it's available in your shell."
	default:
		return "The shell start did not complete as expected. This is a chance to try a different command or approach. The shell is still learning, and so are you! Would you like to try starting the command again with adjustments?"
	}
}

// shell_read_error guides the LLM when shell read fails.
func ShellReadError(reason string) string {
	switch {
	case reason == "":
		return "Could not read the shell output. The command may not be running, the ID may be invalid, or the output may be empty. Try: ensuring the command is running and the ID is correct, then reading again."
	case strings.Contains(reason, "no background command"):
		return "No background command with that ID was found. Please ensure the command is running and the ID is correct, then try reading again."
	default:
		return "The shell read did not complete as expected. This is a chance to try a different approach. The shell is still learning, and so are you! Would you like to check the command status and try again?"
	}
}

// shell_write_error guides the LLM when shell write fails.
func ShellWriteError(reason string) string {
	switch {
	case reason == "":
		return "Could not write to the shell input. The command may not be running, the ID may be invalid, or the input may have been closed. Try: ensuring the command is running and the ID is correct, then writing again."
	case strings.Contains(reason, "no background command"):
		return "No background command with that ID was found. Please ensure the command is running and the ID is correct, then try writing again."
	default:
		return "The shell write did not complete as expected. This is a chance to try a different approach. The shell is still learning, and so are you! Would you like to check the command status and try again?"
	}
}

// shell_stop_error guides the LLM when shell stop fails.
func ShellStopError(reason string) string {
	switch {
	case reason == "":
		return "Could not stop the shell command. The command may not be running, or it may have already stopped. Try: ensuring the command is running and trying to stop it again."
	case strings.Contains(reason, "no background command"):
		return "No background command with that ID was found. Please ensure the command is running and the ID is correct, then try stopping again."
	default:
		return "The shell stop did not complete as expected. This is a chance to try a different approach. The shell is still learning, and so are you! Would you like to try stopping the command again?"
	}
}

// shell_list_error guides the LLM when shell list fails.
func ShellListError(reason string) string {
	switch {
	case reason == "":
		return "Could not list the background commands. The shell may not be running or the command list may be empty. Try: ensuring the shell is running and trying again."
	case strings.Contains(reason, "no background"):
		return "No background commands are currently running. The shell may have finished all commands."
	default:
		return "The shell list did not complete as expected. This is a chance to try a different approach. The shell is still learning, and so are you! Would you like to check the shell status and try again?"
	}
}

// ── filesystem tools ─────────────────────────────────────────────────────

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

// fs_read_error guides the LLM when file read fails.
func FsReadError(reason string) string {
	switch {
	case reason == "":
		return "Could not read the file. The path may be invalid, access may be denied, or the file may be empty or binary. Try: checking the path, ensuring you have read permissions, or specifying a different file."
	case strings.Contains(reason, "path"):
		return "The path could not be accessed. Please verify the path is correct and you have read permissions. Try: using an absolute path or checking your folder access."
	case strings.Contains(reason, "binary"):
		return "The file may be binary and cannot be read as text. Try: reading the file in base64 format, or specifying a different file."
	default:
		return "Could not read the file. This is a chance to verify the path and your access permissions, or try a different file or format."
	}
}

// fs_write_error guides the LLM when file write fails.
func FsWriteError(reason string) string {
	switch {
	case reason == "":
		return "Could not write to the file. The path may be invalid, access may be denied, or the file may be read-only. Try: checking the path, ensuring you have write permissions, or specifying a different file."
	case strings.Contains(reason, "path"):
		return "The path could not be accessed. Please verify the path is correct and you have write permissions. Try: using an absolute path or checking your folder access."
	case strings.Contains(reason, "read-only"):
		return "The file is read-only. Please change the file permissions or choose a different file to write to."
	default:
		return "Could not write to the file. This is a chance to verify the path and your permissions, or try a different file or location."
	}
}

// fs_mkdir_error guides the LLM when folder creation fails.
func FsMkdirError(reason string) string {
	switch {
	case reason == "":
		return "Could not create the folder. The path may be invalid, access may be denied, or parent folders may not exist. Try: specifying a valid path, or ensuring you have permission to create folders at that location."
	case strings.Contains(reason, "path") || strings.Contains(reason, "access"):
		return "The path could not be accessed. Please verify the path is correct and you have permission to create folders. Try: using an absolute path from your home folder."
	default:
		return "Could not create the folder. This is a chance to try a different path or approach. Check the path specification and your permissions, or explore creating a folder in a different location."
	}
}

// fs_move_error guides the LLM when file/folder move fails.
func FsMoveError(reason string) string {
	switch {
	case reason == "":
		return "Could not move or rename the file or folder. The path may be invalid, access may be denied, or the destination may already exist. Try: checking the source and destination paths, ensuring you have move permissions, and that the destination does not already exist."
	case strings.Contains(reason, "path") || strings.Contains(reason, "already exists"):
		return "The destination path already exists or could not be accessed. Please verify both the source and destination paths are correct and you have the necessary permissions."
	default:
		return "Could not move or rename the file or folder. This is a chance to verify the paths and your permissions, or try moving to a different location."
	}
}

// fs_delete_error guides the LLM when file/folder deletion fails.
func FsDeleteError(reason string) string {
	switch {
	case reason == "":
		return "Could not delete the file or folder. The path may be invalid, access may be denied, or the item may be in use. Try: checking the path, ensuring nothing is using it, and confirming you have deletion permissions."
	case strings.Contains(reason, "path") || strings.Contains(reason, "access") || strings.Contains(reason, "in use"):
		return "The path could not be accessed or the item is currently in use. Please close any applications using the item and verify the path is correct. Try: checking permissions and the item status."
	default:
		return "Could not delete the file or folder. This is a chance to verify the path and your permissions, or try a different item to delete."
	}
}

// ── web/tools ────────────────────────────────────────────────────────────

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

// gmail_send_error guides the LLM when gmail send fails.
func GmailSendError(reason string) string {
	switch {
	case reason == "":
		return "Could not send the Gmail message. The Gmail tab may not be active, the message format may be invalid, or there may be a network issue. Try: ensuring the Gmail tab is active, checking the message format, and trying again."
	case strings.Contains(reason, "Gmail did not say"):
		return "Gmail did not confirm the message was sent. Please check the Gmail tab for any errors or confirmation, and ensure you're logged in. Try: sending the message again with the send flag set to true."
	case strings.Contains(reason, "invalid mailto"):
		return "The email address format may be invalid. Please provide a valid email address and try again."
	default:
		return "Could not send the Gmail message. This is a chance to verify the message format and Gmail tab status, or try sending again with correct settings."
	}
}

// instagram_dm_error guides the LLM when Instagram DM fails.
func InstagramDmError(reason string) string {
	switch {
	case reason == "":
		return "Could not send the Instagram direct message. The Instagram tab may not be active, the user handle may be invalid, or there may be a network issue. Try: ensuring the Instagram tab is active, checking the user handle, and trying again."
	case strings.Contains(reason, "cannot be typed into"):
		return "The message field could not be typed into. Please click the message field first, then try sending again, or use computer_click and computer_type to interact with the page."
	default:
		return "Could not send the Instagram direct message. This is a chance to verify the tab status and user handle, or try interacting with the page using computer_click and computer_type."
	}
}

// whatsapp_send_error guides the LLM when WhatsApp send fails.
func WhatsappSendError(reason string) string {
	switch {
	case reason == "":
		return "Could not send the WhatsApp message. The WhatsApp tab may not be active, the phone number may be invalid, or there may be a network issue. Try: ensuring the WhatsApp tab is active, checking the phone number format, and trying again."
	case strings.Contains(reason, "cannot be typed into"):
		return "The message field could not be typed into. Please click the message field first, then try sending again, or use computer_click and computer_type to interact with the page."
	default:
		return "Could not send the WhatsApp message. This is a chance to verify the tab status and phone number, or try interacting with the page using computer_click and computer_type."
	}
}

// linkedin_message_error guides the LLM when LinkedIn message fails.
func LinkedinMessageError(reason string) string {
	switch {
	case reason == "":
		return "Could not send the LinkedIn message. The LinkedIn profile may not be open, the message field may not be accessible, or there may be a network issue. Try: ensuring the LinkedIn profile is open, pressing Message, and trying again."
	case strings.Contains(reason, "profile is the full"):
		return "The profile address must be the full LinkedIn URL. Please provide the complete https address of the LinkedIn profile and try again."
	default:
		return "Could not send the LinkedIn message. This is a chance to verify the profile URL and message field access, or try again with correct settings."
	}
}

// run_script_error guides the LLM when run script fails.
func RunScriptError(reason string) string {
	switch {
	case reason == "":
		return "The script did not complete. The steps may be missing or invalid, or the script engine may not support the requested operations. Try: ensuring the steps list includes valid operations (op, if, repeat, while, wait, set, try) and their correct arguments, then running the script again."
	case strings.Contains(reason, "steps is needed"):
		return "The steps list is needed and must include a valid list of operations (or if / repeat / while / wait / set / try). Please provide a valid steps list and try again."
	default:
		return "The script did not complete as expected. This is a chance to try a different approach. The script engine is still learning, and so are you! Would you like to review the steps and try again with valid operations?"
	}
}

// browser_batch_error guides the LLM when browser batch fails.
func BrowserBatchError(reason string) string {
	switch {
	case reason == "":
		return "The browser batch action did not complete. The steps may be missing invalid operations, or the browser may not support the requested sequence. Try: ensuring each step has a valid operation and correct arguments, then running the batch again."
	case strings.Contains(reason, "steps is needed"):
		return "The steps list is needed and must include a valid list of operations. Please ensure every step includes a valid tool name and its arguments, then run the batch again."
	default:
		return "The browser batch action did not complete as expected. This is a chance to try a different approach. The browser is still learning, and so are you! Would you like to review the steps and try again with valid operations?"
	}
}

// browser_close_tab_error guides the LLM when browser close tab fails.
func BrowserCloseTabError(reason string) string {
	switch {
	case reason == "":
		return "Could not close the tab. The tab may already be closed, the tab ID may be invalid, or the browser may have restrictions. Try: ensuring the tab ID is correct and the tab is open, then trying again."
	case strings.Contains(reason, "gone"):
		return "The tab is already gone (closed or navigated away). Please check the tab ID and current browser state, then try again."
	default:
		return "The browser close tab action did not complete as expected. This is a chance to try a different approach. The browser is still learning, and so are you! Would you like to try closing the tab again or check the tab status?"
	}
}

// browser_tab_actions_error guides the LLM when browser tab actions fails.
func BrowserTabActionsError(reason string) string {
	switch {
	case reason == "":
		return "Could not perform the tab action. The action may be unknown, the tab ID may be invalid, or the browser may not support that action. Try: ensuring the tab ID is correct and the action is valid (pin, unpin, mute, unmute, duplicate, reload, discard, move, zoom)."
	case strings.Contains(reason, "unknown tab action"):
		return "The tab action is unknown. Please use one of the valid actions: pin, unpin, mute, unmute, duplicate, reload, discard, move, or zoom. Check the tab ID and try again."
	default:
		return "The browser tab action did not complete as expected. This is a chance to try a different approach. The browser is still learning, and so are you! Would you like to try a different tab action or check the tab ID?"
	}
}