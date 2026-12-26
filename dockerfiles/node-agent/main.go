package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
	"github.com/kaichao/gopkg/errors"
	"github.com/kaichao/gopkg/exec"
	"github.com/kaichao/gopkg/self"
	"github.com/sirupsen/logrus"
)

var (
	actions = map[string]func(string, map[string]string) int{
		"": defaultFunc,
		// 动态调度场景下，node-agent可能会启动超过一次；
		// 若该node上已有一个node-agent运行，则需要退出一个实例，以便维持单节点仅一个node-agent运行
		"update-sleep-count": doUpdateSleepCount,
		// 执行shell命令
		"shell-exec": doShellExec,
		// 按需采集节点指标并上报快照
		"collect-metrics": doCollectMetrics,
		// 新增定时任务
		"new-cron": doNewCron,
		// 修改心跳间隔
		"update-heartbeat-interval": doUpdateHeartbeatInterval,
	}
)

func main() {

	defer func() {
		if err := recover(); err != nil {
			fmt.Fprintf(os.Stderr, "[PANIC] err: %v\nstack: %s\n", err,
				self.GetCurrentGoroutineStack())
		}
	}()

	if len(os.Args) < 3 {
		logrus.Errorf("cmdline param needed\n")
		os.Exit(1)
	}

	fmt.Printf("SLURM_JOB_ID:%s\n", os.Getenv("SLURM_JOB_ID"))
	logrus.Infof("01, after number of arguments verification, message-body:%s,message-header:%s.\n",
		os.Args[1], os.Args[2])
	headers := make(map[string]string)
	if err := json.Unmarshal([]byte(os.Args[2]), &headers); err != nil {
		logrus.Errorf("err:%v\n", err)
		os.Exit(2)
	}

	doAction := actions[headers["action"]]
	if doAction == nil {
		logrus.Warnf("action=%s not set in node-agent, message=%s\n",
			headers["action"], os.Args[1])
		os.Exit(4)
	}

	// ignore prefix timestamp
	ss := strings.SplitN(os.Args[1], ",", 2)
	var message string
	if len(ss) == 2 {
		message = ss[1]
	} else if headers["action"] == "collect-metrics" {
		// collect-metrics 不需要消息体；task body 使用无逗号时间戳，避免
		// task.SplitTaskLine 把 "ts," 误解析为 sink-module。
		message = os.Args[1]
	} else {
		fmt.Fprintf(os.Stderr, "Message format for node-agent should be: ${timestamp},message-body\n")
		os.Exit(5)
	}

	exitCode := doAction(message, headers)
	if exitCode != 0 {
		logrus.Errorf("error found, error-code=%d\n", exitCode)
	}
	os.Exit(exitCode)
}

func defaultFunc(message string, headers map[string]string) int {
	fmt.Fprintf(os.Stderr, "Default function not set!\n")
	return 99
}

func doUpdateSleepCount(message string, headers map[string]string) int {
	agentEnvFile := workDir + "/.scalebox/agent.env"

	if envMap, err := godotenv.Read(agentEnvFile); err == nil {
		numSleepCount, _ := strconv.Atoi(envMap["NUM_SLEEP_COUNT"])
		if strings.HasPrefix(message, "+") {
			n, _ := strconv.Atoi(message[1:])
			numSleepCount += n
		} else if strings.HasPrefix(message, "-") {
			n, _ := strconv.Atoi(message[1:])
			numSleepCount -= n
		} else {
			n, _ := strconv.Atoi(message)
			numSleepCount = n
		}
		envMap["NUM_SLEEP_COUNT"] = strconv.Itoa(numSleepCount)
		if err = godotenv.Write(envMap, agentEnvFile); err != nil {
			logrus.Warnf("error while writing file %s, err-info:%v\n", agentEnvFile, err)
			return 3
		}
	} else {
		logrus.Warnf("err:%v\n", err)
		return 2
	}

	return 0
}
func doShellExec(message string, headers map[string]string) int {
	// base64-decoding
	decodedBytes, err := base64.StdEncoding.DecodeString(message)
	if err != nil {
		logrus.Errorln("Error decoding:", err)
		return 1
	}
	cmdTxt := string(decodedBytes)

	stdout, stderr, err := exec.RunReturnAll(cmdTxt, 10)
	fmt.Printf("stdout for shell-exec:\n%s\n", stdout)
	fmt.Fprintf(os.Stderr, "stderr for shell-exec:\n%s\n", stderr)
	if err != nil {
		code := errors.GetCode(err)
		logrus.Errorf("exec-shell-cmd,cmd:%s\nerr-info:%v\n", cmdTxt, err)
		if code <= 0 {
			code = 125
		}
		return code
	}
	return 0
}

func doCollectMetrics(message string, headers map[string]string) int {
	const collectScript = "/app/share/bin/collect-metrics.sh"
	const reportScript = "/app/share/bin/report-host-status.sh"

	stdout, stderr, err := exec.RunReturnAll(collectScript, 10)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stderr for collect-metrics:\n%s\n", stderr)
		logrus.Errorf("exec collect-metrics failed, err-info:%v\n", err)
		code := errors.GetCode(err)
		if code <= 0 {
			code = 125
		}
		return code
	}
	fmt.Printf("stdout for collect-metrics:\n%s\n", stdout)

	if err := os.MkdirAll("/tmp/scalebox", 0o755); err != nil {
		logrus.Errorf("mkdir /tmp/scalebox failed: %v", err)
		return 1
	}
	f, err := os.CreateTemp("/tmp/scalebox", "metrics-*.json")
	if err != nil {
		logrus.Errorf("create metrics temp file failed: %v", err)
		return 1
	}
	tmpPath := f.Name()
	defer os.Remove(tmpPath)
	if _, err := f.WriteString(stdout); err != nil {
		f.Close()
		logrus.Errorf("write metrics temp file failed: %v", err)
		return 1
	}
	if err := f.Close(); err != nil {
		logrus.Errorf("close metrics temp file failed: %v", err)
		return 1
	}

	quoted := "'" + strings.ReplaceAll(tmpPath, "'", `'\''`) + "'"
	rstout, rstderr, rerr := exec.RunReturnAll(reportScript+" "+quoted, 30)
	fmt.Printf("stdout for report-host-status:\n%s\n", rstout)
	if rstderr != "" {
		fmt.Fprintf(os.Stderr, "stderr for report-host-status:\n%s\n", rstderr)
	}
	if rerr != nil {
		logrus.Errorf("exec report-host-status failed, err-info:%v\n", rerr)
		code := errors.GetCode(rerr)
		if code <= 0 {
			code = 125
		}
		return code
	}
	return 0
}

func doNewCron(message string, headers map[string]string) int {
	return 0
}

func doUpdateHeartbeatInterval(message string, headers map[string]string) int {
	return 0
}
