package node

// FullDiskAccess reports whether a Mac's agent has Full Disk Access, as
// the agent asks it on a timer whether it's on duty or not, and applies
// whenever the answer changes (#463). Started and EnrollAccepted carry
// the first answer. It changes neither the node's state nor its intent:
// while the node is paused, it shows as a NoticeFullDiskAccess, so a
// newly enrolled Mac says it needs Full Disk Access before anyone
// resumes it. On duty, each slot's preparation asks again, and a slot
// that can't start for want of it fails with NoFullDiskAccess, which
// makes the node Degraded. An agent that can't tell, and one on Linux or
// Windows, applies none.
type FullDiskAccess struct{ Granted bool }

func (FullDiskAccess) event() {}
