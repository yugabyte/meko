package tsql

import (
	"sort"
	"strings"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/model"
)

// PatternTags are the body features that shape how a code object must be
// rewritten. They form the pattern part of a code object's signature.
var PatternTags = map[string]bool{
	"cursor": true, "temp_table": true, "table_variable": true, "output_param": true,
	"dynamic_sql": true, "merge": true, "try_catch": true, "xml_methods": true,
	"cross_db": true, "linked_server": true,
}

// MappedFuncs are built-in functions whose Postgres spelling or semantics
// differ. Each one used becomes a sqlserver:fn:<name> signature.
var MappedFuncs = map[string]bool{
	"isnull": true, "len": true, "charindex": true, "dateadd": true, "datediff": true,
	"datepart": true, "datename": true, "convert": true, "getdate": true, "getutcdate": true,
	"sysdatetime": true, "sysutcdatetime": true, "sysdatetimeoffset": true, "newid": true,
	"newsequentialid": true, "scope_identity": true, "iif": true, "string_agg": true,
	"format": true, "stuff": true, "patindex": true, "eomonth": true, "try_convert": true,
	"isnumeric": true, "switchoffset": true, "todatetimeoffset": true, "hashbytes": true,
	"replicate": true, "space": true, "quotename": true, "error_message": true,
	"error_number": true, "object_id": true, "openjson": true, "json_value": true,
}

// KnownTypes are SQL Server type names recognized in parameter and variable
// declarations.
var KnownTypes = map[string]bool{
	"bit": true, "tinyint": true, "smallint": true, "int": true, "bigint": true,
	"decimal": true, "numeric": true, "money": true, "smallmoney": true, "float": true,
	"real": true, "date": true, "time": true, "datetime": true, "datetime2": true,
	"smalldatetime": true, "datetimeoffset": true, "char": true, "varchar": true,
	"nchar": true, "nvarchar": true, "text": true, "ntext": true, "binary": true,
	"varbinary": true, "image": true, "uniqueidentifier": true, "xml": true,
	"rowversion": true, "timestamp": true, "hierarchyid": true, "sql_variant": true,
	"geography": true, "geometry": true, "sysname": true,
}

var xmlMethods = map[string]bool{"value": true, "nodes": true, "query": true, "exist": true, "modify": true}

var hierarchyMethods = map[string]bool{
	"getancestor": true, "getdescendant": true, "getlevel": true, "getroot": true,
	"isdescendantof": true, "getreparentedvalue": true, "tostring": true,
}

// analyzeCode fills tags, funcs, features and types for a code object.
// toks starts right after the object name.
func analyzeCode(obj *model.CodeObject, toks []Token) {
	tags, funcs, feats, types := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}

	// Parameters of a procedure run up to the first top-level AS.
	if obj.Kind == model.Procedure {
		depth := 0
		for _, t := range toks {
			if t.IsPunct("(") {
				depth++
			} else if t.IsPunct(")") {
				depth--
			}
			if depth == 0 && t.Is("AS") {
				break
			}
			if t.Is("OUTPUT") || t.Is("OUT") {
				tags["output_param"] = true
			}
		}
	}

	ExprFeatures(toks, funcs, feats)

	for i, t := range toks {
		next := func(k int) Token {
			if i+k < len(toks) {
				return toks[i+k]
			}
			return Token{}
		}
		switch {
		case t.Is("CURSOR"):
			tags["cursor"] = true
		case t.Kind == Temp:
			tags["temp_table"] = true
		case t.Is("DECLARE") && next(1).Kind == Var && next(2).Is("TABLE"):
			tags["table_variable"] = true
		case t.Is("sp_executesql"):
			tags["dynamic_sql"] = true
		case (t.Is("EXEC") || t.Is("EXECUTE")) && (next(1).IsPunct("(") || (next(1).Kind == Var && !next(2).IsPunct("="))):
			tags["dynamic_sql"] = true
		case t.Is("MERGE"):
			tags["merge"] = true
		case t.Is("BEGIN") && next(1).Is("TRY"):
			tags["try_catch"] = true
		case t.Is("FOR") && next(1).Is("XML"):
			tags["xml_methods"] = true
		case t.Is("OPENQUERY"), t.Is("OPENROWSET"), t.Is("OPENDATASOURCE"):
			tags["linked_server"] = true
		case t.Kind == Var && next(1).Kind == Word && KnownTypes[strings.ToLower(next(1).Text)]:
			types[strings.ToLower(next(1).Text)] = true
		case t.Is("BEGIN") && (next(1).Is("TRAN") || next(1).Is("TRANSACTION")):
			feats["transaction"] = true
		case t.Is("THROW"), t.Is("RAISERROR"):
			feats["raise_error"] = true
		}
		// Dotted names: a.b.c is cross-database, a.b.c.d is a linked server,
		// unless the last part is a method call such as x.a.value(...).
		if (t.Kind == Word || t.Kind == Ident) && (i == 0 || !toks[i-1].IsPunct(".")) {
			parts, j := 1, i
			for j+2 < len(toks) && toks[j+1].IsPunct(".") && (toks[j+2].Kind == Word || toks[j+2].Kind == Ident) {
				parts++
				j += 2
			}
			method := j+1 < len(toks) && toks[j+1].IsPunct("(")
			if method && parts >= 2 {
				m := strings.ToLower(toks[j].Text)
				if xmlMethods[m] {
					tags["xml_methods"] = true
				}
				if hierarchyMethods[m] {
					feats["hierarchyid_methods"] = true
				}
				parts--
			}
			if parts == 3 && !method {
				tags["cross_db"] = true
			}
			if parts >= 4 {
				tags["linked_server"] = true
			}
		}
		if t.Kind == Var && next(1).IsPunct(".") && next(2).Kind == Word && xmlMethods[strings.ToLower(next(2).Text)] && next(3).IsPunct("(") {
			tags["xml_methods"] = true
		}
	}
	obj.Tags = sortedKeys(tags)
	obj.Funcs = sortedKeys(funcs)
	obj.Features = sortedKeys(feats)
	obj.TypesUsed = sortedKeys(types)
}

// ExprFeatures collects mapped function calls and expression-level features
// (TOP, @@ROWCOUNT, hierarchyid methods) from a token stream.
func ExprFeatures(toks []Token, funcs, feats map[string]bool) {
	for i, t := range toks {
		if t.Kind == Word && i+1 < len(toks) && toks[i+1].IsPunct("(") && (i == 0 || !toks[i-1].IsPunct(".")) {
			if f := strings.ToLower(t.Text); MappedFuncs[f] {
				funcs[f] = true
			}
		}
		if t.Kind == Word && i > 0 && toks[i-1].IsPunct(".") && i+1 < len(toks) && toks[i+1].IsPunct("(") && hierarchyMethods[strings.ToLower(t.Text)] {
			feats["hierarchyid_methods"] = true
		}
		if t.Is("TOP") {
			feats["top"] = true
			for k := i + 1; k < len(toks) && k < i+8; k++ {
				if toks[k].Is("WITH") && k+1 < len(toks) && toks[k+1].Is("TIES") {
					feats["top_with_ties"] = true
				}
			}
		}
		if t.Kind == Var && strings.EqualFold(t.Text, "@@ROWCOUNT") {
			feats["rowcount"] = true
		}
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
