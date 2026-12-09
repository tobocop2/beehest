package link

// ControlFolderFor makes the control folder as the user with the uid, so a test can play a folder of another user.
func ControlFolderFor(state string, uid int) (string, error) { return controlFolder(state, uid) }
