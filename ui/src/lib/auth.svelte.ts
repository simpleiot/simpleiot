// The signed-in user, kept in localStorage under the key and in the shape
// the UI at "/" uses, so one sign-in serves both UIs.

export interface User {
	token: string
	email: string
	// what the server said at sign-in about the instance's defaults; see
	// SecurityNotice
	defaultPassword?: boolean
	noAuthToken?: boolean
}

const storageKey = "storage"

function load(): User | null {
	try {
		const raw = localStorage.getItem(storageKey)
		if (!raw) {
			return null
		}
		const parsed: unknown = JSON.parse(raw)
		if (typeof parsed !== "object" || parsed === null || !("user" in parsed)) {
			return null
		}
		const { user } = parsed
		if (
			typeof user === "object" &&
			user !== null &&
			"token" in user &&
			"email" in user &&
			typeof user.token === "string" &&
			typeof user.email === "string" &&
			user.token !== ""
		) {
			return {
				token: user.token,
				email: user.email,
				defaultPassword: "defaultPassword" in user && user.defaultPassword === true,
				noAuthToken: "noAuthToken" in user && user.noAuthToken === true,
			}
		}
	} catch {
		// unreadable storage is no user
	}
	return null
}

function save(user: User | null) {
	try {
		localStorage.setItem(storageKey, JSON.stringify({ user }))
	} catch {
		// storage may be unavailable; the session still works until reload
	}
}

// sessionEnded is the notice the sign-in page shows when the server
// refuses the stored sign-in, such as when it has expired
export const sessionEnded = "Your session has ended. Please sign in again."

class Auth {
	user = $state<User | null>(load())
	// notice says why the user was signed out, for the sign-in page
	notice = $state("")

	constructor() {
		// another tab, or the UI at "/", signing in or out
		window.addEventListener("storage", (e) => {
			if (e.key === storageKey || e.key === null) {
				this.user = load()
			}
		})
	}

	signIn(user: User) {
		save(user)
		this.notice = ""
		this.user = user
	}

	signOut(notice = "") {
		save(null)
		this.notice = notice
		this.user = null
	}
}

export const auth = new Auth()
