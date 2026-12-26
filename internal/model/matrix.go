package model

import (
	"fmt"
	"reflect"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

// Matrix decodes RawMatrix YAML node
func (j *Job) Matrix() map[string][]interface{} {
	if j.Strategy.RawMatrix.Kind == yaml.MappingNode {
		var val map[string][]interface{}
		if !decodeNode(j.Strategy.RawMatrix, &val) {
			return nil
		}
		return val
	}
	return nil
}

// A dynamic include may evaluate to a sequence of mappings.
func matrixEntries(key string, raw []interface{}) ([]map[string]interface{}, error) {
	var entries []map[string]interface{}
	for i, v := range raw {
		group := []interface{}{v}
		if nested, ok := v.([]interface{}); ok && key == "include" {
			group = nested
		}
		for _, item := range group {
			entry, ok := item.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("matrix %s[%d] must contain a mapping", key, i)
			}
			if len(entry) > 0 || key == "include" {
				entries = append(entries, entry)
			}
		}
	}
	return entries, nil
}

// GetMatrixes returns the matrix cross product
// It skips includes and hard fails excludes for non-existing keys
func (j *Job) GetMatrixes() ([]map[string]interface{}, error) {
	matrixes := make([]map[string]interface{}, 0)
	if j.Strategy != nil {
		j.Strategy.FailFast = j.Strategy.GetFailFast()
		j.Strategy.MaxParallel = j.Strategy.GetMaxParallel()

		if j.Strategy.RawMatrix.Kind == yaml.MappingNode {
			var m map[string][]interface{}
			if err := j.Strategy.RawMatrix.Decode(&m); err != nil {
				return nil, fmt.Errorf("invalid matrix: %w", err)
			}
			extraIncludes := make([]map[string]interface{}, 0)
			includes, err := matrixEntries("include", m["include"])
			if err != nil {
				return nil, err
			}
			excludes, err := matrixEntries("exclude", m["exclude"])
			if err != nil {
				return nil, err
			}
			delete(m, "include")
			delete(m, "exclude")
			for _, e := range excludes {
				for key := range e {
					if _, ok := m[key]; !ok {
						return nil, fmt.Errorf("the workflow is not valid. Matrix exclude key %q does not match any key within the matrix", key)
					}
				}
			}
			const maxMatrixJobs = 256
			for matrix := range common.CartesianProduct(m, excludes...) {
				if len(matrixes) == maxMatrixJobs {
					return nil, fmt.Errorf("matrix exceeds %d jobs", maxMatrixJobs)
				}
				matrixes = append(matrixes, matrix)
			}
			for _, include := range includes {
				matched := false
				for _, matrix := range matrixes {
					if includeMatches(matrix, include, m) {
						matched = true
						log.Debugf("Adding include values '%v' to existing entry", include)
						for k, v := range include {
							matrix[k] = v
						}
					}
				}
				if !matched {
					if len(matrixes)+len(extraIncludes) == maxMatrixJobs {
						return nil, fmt.Errorf("matrix exceeds %d jobs", maxMatrixJobs)
					}
					extraIncludes = append(extraIncludes, include)
				}
			}
			for _, include := range extraIncludes {
				log.Debugf("Adding include '%v'", include)
				matrixes = append(matrixes, include)
			}
			// Preserve the implicit singleton for absent or empty axes, but
			// never recreate an unparameterized job after all cells were excluded.
			if len(matrixes) == 0 && !hasBaseCombination(m) {
				matrixes = append(matrixes, make(map[string]interface{}))
			}
		} else {
			matrixes = append(matrixes, make(map[string]interface{}))
		}
	} else {
		matrixes = append(matrixes, make(map[string]interface{}))
		log.Debugf("Empty Strategy, matrixes=%v", matrixes)
	}
	return matrixes, nil
}

func hasBaseCombination(axes map[string][]any) bool {
	for _, values := range axes {
		if len(values) == 0 {
			return false
		}
	}
	return len(axes) > 0
}

func includeMatches(a map[string]interface{}, b map[string]interface{}, m map[string][]interface{}) bool {
	for aKey, aVal := range a {
		_, useKey := m[aKey]
		if bVal, ok := b[aKey]; useKey && ok && !reflect.DeepEqual(aVal, bVal) {
			return false
		}
	}
	return true
}
