package classmesh_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/ClassMesh/classmesh"
	"github.com/ClassMesh/classmesh/rules"
)

func Example() {
	ruleStage, err := rules.New([]rules.Rule{{ID: "question-terminal", Category: "question", Regex: []string{`[?？]['")\]}»’”›]*$`}}})
	if err != nil {
		panic(err)
	}

	mesh, err := classmesh.New(ruleStage)
	if err != nil {
		panic(err)
	}

	result, err := mesh.Classify(context.Background(), classmesh.Record{ID: "sentence-1", Kind: classmesh.KindText, Data: []byte("Ready?")})
	if err != nil {
		panic(err)
	}

	fmt.Printf("category=%s confidence=%.0f stage=%s\n", result.Category, result.Confidence, result.Stage)
}

type saturationStage struct{}

func (saturationStage) Name() string { return "saturation" }

func (saturationStage) Classify(_ context.Context, r classmesh.Record) (classmesh.Classification, error) {
	weights, _ := r.Fields["weights"].([]float64)
	if len(weights) == 0 || len(weights) != len(r.Data) {
		return classmesh.Classification{}, classmesh.ErrUnclassified
	}

	// The weights sum to one. Each saturated sensor contributes its weight.
	var score float64
	for i, reading := range r.Data {
		if reading == 0xff {
			score += weights[i]
		}
	}
	return classmesh.Classification{Category: "saturated", Confidence: score}, nil
}

func ExampleRecord_binary() {
	gate, err := classmesh.NewGate(0.75)
	if err != nil {
		panic(err)
	}
	mesh, err := classmesh.New(classmesh.WithGate(saturationStage{}, gate))
	if err != nil {
		panic(err)
	}

	fields := map[string]any{"weights": []float64{0.75, 0.25}}
	for i, data := range [][]byte{{0xff, 0x00}, {0x00, 0xff}} {
		r := classmesh.Record{
			ID:     fmt.Sprintf("sample-%d", i+1),
			Kind:   classmesh.KindRecord,
			Data:   data,
			Fields: fields,
		}
		result, err := mesh.Classify(context.Background(), r)
		if errors.Is(err, classmesh.ErrUnclassified) {
			fmt.Printf("% x: unclassified\n", r.Data)
			continue
		}
		if err != nil {
			panic(err)
		}
		fmt.Printf("% x: %s %g\n", r.Data, result.Category, result.Confidence)
	}
	// Output:
	// ff 00: saturated 0.75
	// 00 ff: unclassified
}
