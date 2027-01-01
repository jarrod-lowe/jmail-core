// Package job has the messages that the function clock sends, and the function jobs does.
package job

// Job is something to do for one account. It has nothing that the person wrote.
type Job struct {
	Task    string `json:"task"`    // one of those below
	Account string `json:"account"` // the account's ID, which is all that the job can reach
}

// TimeComes is the task of running the rules for each thread whose day has come.
const TimeComes = "time-comes"
