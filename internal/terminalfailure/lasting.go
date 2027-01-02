package terminalfailure

import (
	"regexp"
	"strconv"
)

var (
	// failedStatusRE is the HTTP status in the words a turn failed with: «API Error: 401 …», «… (404): …» (failTerminal's
	// own), «unexpected status 403».
	failedStatusRE = regexp.MustCompile(`(?i)(?:\bapi\s*error\s*[:(]?\s*|\bstatus(?:\s+code)?\s*:?\s*|\()([1-5]\d\d)\b`)
	// refusedWordsRE are the refusals the CLIs say without a status: the sign-in or the key, the model, the plan.
	refusedWordsRE = regexp.MustCompile(`(?i)\binvalid (?:api key|x-api-key|authentication)|\bplease run /login\b|\bnot logged in\b|\bauthentication_error\b|\bpermission_error\b|` +
		`account is on hold|claude\.ai/restricted|` +
		`\bissue with the selected model\b|\bmodel_not_found\b|\bmodel\b.{0,120}\b(?:does not exist|may not exist|is not supported)\b|` +
		`\bcredit balance is too low\b|\binsufficient (?:balance|credits?|funds)\b`)
)

// Lasting says whether the words a turn failed with name a reason that asking again does not change: a refused key, a model
// that is not there, a plan that ran out. A throttle, the vendor's own error and no answer may pass.
func Lasting(detail string) bool {
	if IsCloudflareBlock(detail) {
		return false
	}
	if terminalCodeRE.MatchString(detail) || usageLimitRE.MatchString(detail) || refusedWordsRE.MatchString(detail) {
		return true
	}
	m := failedStatusRE.FindStringSubmatch(detail)
	if m == nil {
		return false
	}
	status, _ := strconv.Atoi(m[1])
	retry, _ := ClassifyStatus(status)
	return retry == RetryNever
}
