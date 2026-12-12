/*
 * Copyright (c) 2025, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package config

import (
	"fmt"
	"sync"

	"cel.dev/cel-go/cel"
	"github.com/wso2/api-platform/sdk/core/celenv"
)

var (
	conditionEnvOnce sync.Once
	conditionEnv     *cel.Env
	conditionEnvErr  error
)

// conditionCELEnv declares the same variables the policy engine declares (celenv), so an
// executionCondition that compiles here also compiles in the engine.
func conditionCELEnv() (*cel.Env, error) {
	conditionEnvOnce.Do(func() {
		vars := celenv.AllVars()
		opts := make([]cel.EnvOption, 0, len(vars))
		for _, v := range vars {
			var t *cel.Type
			switch v.Kind {
			case celenv.Bool:
				t = cel.BoolType
			case celenv.Int:
				t = cel.IntType
			case celenv.MapStringDyn:
				t = cel.MapType(cel.StringType, cel.DynType)
			case celenv.MapStringListString:
				t = cel.MapType(cel.StringType, cel.ListType(cel.StringType))
			case celenv.Object:
				t = cel.ObjectType(v.Object)
			default:
				t = cel.StringType
			}
			opts = append(opts, cel.Variable(v.Name, t))
		}
		conditionEnv, conditionEnvErr = cel.NewEnv(opts...)
	})
	return conditionEnv, conditionEnvErr
}

// validateExecutionCondition rejects an executionCondition that does not compile or does not
// yield a bool (D20). Before, such an API deployed and then failed on every request.
func validateExecutionCondition(expr *string, fieldPath string) []ValidationError {
	if expr == nil || *expr == "" {
		return nil
	}
	env, err := conditionCELEnv()
	if err != nil {
		return []ValidationError{{Field: fieldPath, Message: "executionCondition cannot be checked"}}
	}
	ast, issues := env.Compile(*expr)
	if issues != nil && issues.Err() != nil {
		return []ValidationError{{Field: fieldPath, Message: fmt.Sprintf("executionCondition is not a valid expression: %s", issues.Err())}}
	}
	if ast.OutputType() != cel.BoolType && ast.OutputType() != cel.DynType {
		return []ValidationError{{Field: fieldPath, Message: fmt.Sprintf("executionCondition must be a boolean expression, got %s", ast.OutputType())}}
	}
	return nil
}
