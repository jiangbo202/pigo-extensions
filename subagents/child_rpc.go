package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os/exec"
)

// Foreground and detached workflows use the same Pigo session RPC. The
// resulting session journal can still be reopened with the usual CLI flags.
func runChildRPC(cmd *exec.Cmd, prompt string, output *boundedReply) error {
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer out.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	encoder := json.NewEncoder(in)
	send := func(id int, method string, params any) error {
		return encoder.Encode(map[string]any{"id": id, "method": method, "params": params})
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	type rpcFrame struct {
		ID     int             `json:"id"`
		Method string          `json:"method"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
		Params struct {
			RequestID int `json:"request_id"`
			Event     struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Status string `json:"status"`
			} `json:"event"`
		} `json:"params"`
	}
	read := func() (rpcFrame, error) {
		var frame rpcFrame
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return frame, err
			}
			return frame, errors.New("child session closed before replying")
		}
		return frame, json.Unmarshal(scanner.Bytes(), &frame)
	}
	if err := send(1, "initialize", map[string]int{"protocol_version": 1}); err != nil {
		return err
	}
	frame, err := read()
	var handshake struct {
		Version int `json:"protocol_version"`
	}
	if err != nil || frame.ID != 1 || len(frame.Error) != 0 || json.Unmarshal(frame.Result, &handshake) != nil || handshake.Version != 1 {
		return errors.New("child session RPC handshake failed")
	}
	if err := send(2, "prompt", map[string]string{"text": prompt}); err != nil {
		return err
	}
	frame, err = read()
	var accepted struct {
		Accepted bool `json:"accepted"`
	}
	if err != nil || frame.ID != 2 || len(frame.Error) != 0 || json.Unmarshal(frame.Result, &accepted) != nil || !accepted.Accepted {
		return errors.New("child session RPC rejected the prompt")
	}
	for {
		frame, err := read()
		if err != nil {
			return err
		}
		switch frame.Method {
		case "tool/confirmation", "run/rejected":
			return errors.New("child session requires attention before continuing")
		case "run/event":
			if frame.Params.RequestID != 2 {
				return errors.New("child session returned an unrelated run")
			}
			event := frame.Params.Event
			switch event.Type {
			case "turn_finished":
				output.text.Reset()
				_, _ = output.Write([]byte(event.Text))
			case "run_finished":
				if event.Status != "succeeded" {
					return errors.New("child session run did not succeed")
				}
				if err := send(3, "shutdown", nil); err != nil {
					return err
				}
				for scanner.Scan() {
				}
				if err := scanner.Err(); err != nil {
					return err
				}
				return cmd.Wait()
			}
		}
	}
}
