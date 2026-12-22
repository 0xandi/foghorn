package main

import "github.com/0xandi/foghorn/kit/core"

// Keys of the facts a job can have.
const (
	factSalary  = "salary"
	factApplyBy = "apply_by"
	factPlace   = "place"
	factRemote  = "remote"
)

const roleEmployer = "employer"

// flavour tells the engine what a job is: its words, facts and roles.
var flavour = &core.Flavour{
	Item: "job", Items: "jobs", Results: "Openings", TitleHead: "Job",
	Kinds: []core.Choice{
		{Value: "job", Name: "Job", Plural: "Jobs"},
		{Value: "internship", Name: "Internship", Plural: "Internships", Tag: "Internship"},
		{Value: "freelance", Name: "Freelance", Plural: "Freelance", Tag: "Freelance"},
	},
	KindLabel: "Kind of work",
	Facts: []core.Fact{
		{Key: factSalary, Type: core.FactMoney, Label: "Salary", Full: "Yearly salary", Policy: core.PolicyOwn, Width: "14%"},
		{Key: factApplyBy, Type: core.FactDate, Label: "Apply by", Policy: core.PolicyEarliest, Width: "13%"},
		{Key: factPlace, Type: core.FactPlace, Label: "Place", Policy: core.PolicyUnion},
		{Key: factRemote, Type: core.FactBool, Label: "Remote", Policy: core.PolicyAny},
	},
	Columns:  []string{factSalary, factApplyBy},
	Line:     []string{factPlace, factSalary},
	Deadline: factApplyBy, DaysLabel: "Time left to apply", Days: []int{3, 7, 14},
	Amount: factSalary, Currency: "EUR", Amounts: []float64{40000, 60000, 80000},
	Place: factPlace,
	Roles: []core.Role{{Value: roleEmployer, Name: "Employer", Filter: true}}, OwnRole: roleEmployer, Subline: []string{roleEmployer},
	OrgLabel: "Employer", OrgNoun: "employer", OrgWords: "employer",
	PlatformNote: "They collect jobs of many employers.", OrgNote: "They publish only their own jobs.",
}

// factLines are the employer and the known facts of a job, such as "Apply by: 18 January".
func factLines(it core.Item) []string {
	var lines []string
	if name := flavour.SublineOf(nil, it); name != "" {
		lines = append(lines, "Employer: "+name)
	}
	for _, fa := range flavour.Facts {
		if text, ok := flavour.FactText(fa.Key, it); ok {
			lines = append(lines, fa.Label+": "+text)
		}
	}
	return lines
}

// cardLines are the lines of an alert card: the facts, and which search found
// the job.
func cardLines(it core.Item) []string {
	return append(factLines(it), "Found by "+it.Reason)
}
