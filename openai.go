package main

import (
	"bytes"
	"context"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2/quick"
	"github.com/lrstanley/girc"
	openai "github.com/sashabaranov/go-openai"
	"golang.org/x/net/proxy"
)

func DoChatGPTRequest(
	appConfig *TomlConfig,
	gptMemory *[]openai.ChatCompletionMessage,
	prompt, systemPrompt string,
) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(appConfig.RequestTimeout)*time.Second)
	defer cancel()

	var httpClient http.Client

	if appConfig.LLMProxy != "" {
		proxyURL, err := url.Parse(appConfig.IRCProxy)
		if err != nil {
			cancel()

			return "", err
		}

		dialer, err := proxy.FromURL(proxyURL, &net.Dialer{Timeout: time.Duration(appConfig.RequestTimeout) * time.Second})
		if err != nil {
			cancel()

			return "", err
		}

		httpClient = http.Client{
			Transport: &http.Transport{
				Dial: dialer.Dial,
			},
		}
	}

	config := openai.DefaultConfig(appConfig.Apikey)
	config.HTTPClient = &httpClient

	if appConfig.Endpoint != "" {
		config.BaseURL = appConfig.Endpoint
		log.Print(config.BaseURL)
	}

	gptClient := openai.NewClientWithConfig(config)

	*gptMemory = append(*gptMemory, openai.ChatCompletionMessage{
		Role:    openai.ChatMessageRoleSystem,
		Content: systemPrompt,
	})

	*gptMemory = append(*gptMemory, openai.ChatCompletionMessage{
		Role:    openai.ChatMessageRoleUser,
		Content: prompt,
	})

	resp, err := gptClient.CreateChatCompletion(ctx, openai.ChatCompletionRequest{
		Model:    appConfig.Model,
		Messages: *gptMemory,
	})
	if err != nil {
		return "", err
	}

	return resp.Choices[0].Message.Content, nil
}

func ChatGPTRequestProcessor(
	appConfig *TomlConfig,
	client *girc.Client,
	event girc.Event,
	gptMemory *[]openai.ChatCompletionMessage,
	prompt, systemPrompt string,
) string {
	resp, err := DoChatGPTRequest(appConfig, gptMemory, prompt, systemPrompt)
	if err != nil {
		client.Cmd.ReplyTo(event, "error: "+err.Error())

		return ""
	}

	*gptMemory = append(*gptMemory, openai.ChatCompletionMessage{
		Role:    openai.ChatMessageRoleAssistant,
		Content: resp,
	})

	if len(*gptMemory) > appConfig.MemoryLimit {
		*gptMemory = []openai.ChatCompletionMessage{}

		for _, context := range appConfig.Context {
			*gptMemory = append(*gptMemory, openai.ChatCompletionMessage{
				Role:    openai.ChatMessageRoleAssistant,
				Content: context,
			})
		}
	}

	var writer bytes.Buffer

	err = quick.Highlight(
		&writer,
		resp,
		"markdown",
		appConfig.ChromaFormatter,
		appConfig.ChromaStyle)
	if err != nil {
		client.Cmd.ReplyTo(event, "error: "+err.Error())

		return ""
	}

	return writer.String()
}

func ChatGPTHandler(
	irc *girc.Client,
	holder *atomicConfig,
	vault *Vault,
) {
	attn := newAttention()
	irc.Handlers.AddBg(girc.PRIVMSG, func(client *girc.Client, event girc.Event) {
		handlePrivmsg(holder, vault, client, attn, event)
	})
}

func handlePrivmsg(holder *atomicConfig, vault *Vault, client *girc.Client, attn *attention, event girc.Event) {
	appConfig := holder.Load()
	if quietGame(appConfig, event) {
		return
	}
	if ignoreWhileAsleep(holder, vault, client, event) {
		return
	}
	if redactOperatorMsg(appConfig, event) {
		dispatchAdmin(holder, vault, client, event)

		return
	}
	traceIncoming(appConfig, event)
	if asleepNow(holder) {
		return
	}
	place := logPlace(event)
	if vault != nil && event.Source != nil {
		if err := noteSpoken(vault, place, event.Source.Name, event.Last(), time.Now()); err != nil {
			errorf("%v", err)
		}
	}
	if dispatchAdmin(holder, vault, client, event) {
		return
	}
	speaker := ""
	if event.Source != nil {
		speaker = event.Source.Name
	}
	if nickIgnored(holder.Load(), speaker) {
		infof("ignore nick=%s", speaker)

		return
	}
	_, ok := chatTurn(appConfig, client, event)
	if !ok {
		traceDecision(appConfig, event, false)
		if (appConfig == nil || !appConfig.Verbose) && isPrivateQuery(event) && event.Source != nil {
			infof("ignored dm from %s host %q account %q", event.Source.Name, hostmask(event), accountFromEvent(event))
		}

		return
	}
	nick := ""
	if appConfig != nil {
		nick = appConfig.IrcNick
	}
	effect := attn.offer(place, speaker, nick, event.Last(), isPrivateQuery(event))
	if effect.idle() {
		debugf("idle")

		return
	}
	if len(effect.burst) > 0 {
		infof("attention nick=%s lines=%d", speaker, len(effect.burst))
		speak(holder, vault, client, event, place, burstQuestion(effect.burst))
	}
	if effect.immediate != "" {
		infof("attention nick=%s lines=1", speaker)
		speak(holder, vault, client, event, place, effect.immediate)
	}
}

func speak(holder *atomicConfig, vault *Vault, client *girc.Client, event girc.Event, place, prompt string) {
	appConfig := holder.Load()
	if appConfig == nil || appConfig.Asleep || strings.TrimSpace(prompt) == "" {
		return
	}
	if vault == nil {
		memory := []openai.ChatCompletionMessage{}
		result := ChatGPTRequestProcessor(appConfig, client, event, &memory, prompt, appConfig.SystemPrompt)
		if asleepNow(holder) || strings.TrimSpace(result) == "" {
			return
		}
		traceIRCOut(appConfig, result)
		SendToIRC(client, event, result, appConfig.ChromaFormatter)

		return
	}
	packed := packReply(vault.Root(), appConfig.DossierPath, prompt, place, channelNames(appConfig), time.Now(), appConfig.IrcNick)
	query := searchQuery(prompt, appConfig.IrcNick)
	root := appConfig.DossierPath
	if root == "" {
		root = vault.Root()
	}
	if !notesCover(root, query) && !sirStatsCovered(vault.Root(), query) {
		packed = withWeb(packed, gatherWeb(context.Background(), appConfig.BraveSearchKey, query, SafeFetch, appConfig.Verbose))
	}
	system := replyPrompt(vault.Root(), appConfig.SystemPrompt)
	result, err := lunaChat(context.Background(), appConfig, system, packed, 1024, false, appConfig.Verbose)
	if asleepNow(holder) {
		return
	}
	if err != nil {
		errorf("%v", err)
		traceIRCOut(appConfig, "I could not ask Luna.")
		client.Cmd.Reply(event, "I could not ask Luna.")

		return
	}
	if strings.TrimSpace(result) == "" || asleepNow(holder) {
		return
	}
	traceIRCOut(appConfig, result)
	SendToIRC(client, event, result, "noop")
	if err := noteSpoken(vault, place, appConfig.IrcNick, result, time.Now()); err != nil {
		errorf("%v", err)
	}
}
