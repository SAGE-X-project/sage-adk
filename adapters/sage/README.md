# SAGE 어댑터

`sage-adk` 에이전트가 SAGE 0.9.0-draft.1.1 로 메시지를 주고받게 하는 패키지다. 보내는 메시지마다 서명하고, 검증을 모두 통과한 메시지만 핸들러에 넘긴다.

서명과 검증은 `sage` 의 `core/httpwire` 와 `core/wire` 가 맡는다. 이 패키지가 따로 정한 서명 형식은 없다. 예전 형식(`pkg/agent/core` 의 "Message" 서명, BLAKE3 로 서명하던 ADK 봉투, 4단계 핸드셰이크)은 받지 않는다.

## 구성

| 타입 | 하는 일 |
| --- | --- |
| `Adapter` | 에이전트 하나다. 메시지에 서명해 보내고, 상대가 서명한 답을 검증해 돌려준다. |
| `NetworkServer` | `POST /messages` 로 받은 메시지를 검증한 뒤 핸들러에 넘기고, 핸들러의 답에 서명한다. |
| `KeyManager` | 서명 키를 암호화된 파일로 보관한다. 개인키는 밖으로 내주지 않는다. |
| `DIDResolver` | 설정한 네트워크의 레지스트리 하나에서 에이전트를 찾는다. |

## 준비

1. 서명 키를 만든다. `examples/key-generation` 이 키를 만들고 공개키를 출력한다. PEM, JWK, hex 파일에 든 키는 `sage-crypto import` 로 옮긴다.
2. 에이전트의 DID 와 공개키를 레지스트리에 등록한다. 상대는 레지스트리에 있는 키로만 서명을 확인한다.

## 사용법

```go
cfg := &config.SAGEConfig{
    Network:         "sepolia",
    DID:             "did:sage:ethereum:my-agent",
    RPCEndpoint:     "https://node-a.example",
    RPCEndpoints:    []string{"https://node-b.example"},
    ContractAddress: "0x...",
    PrivateKeyPath:  "./keys", // 키 저장소 디렉터리
}
adapter, err := sage.NewAdapter(cfg, secret.From(passphrase))
```

보내는 쪽:

```go
err = adapter.SetRemoteAgent("did:sage:ethereum:other-agent")
reply, err := adapter.Request(ctx, msg) // 답이 필요 없으면 SendMessage
```

받는 쪽:

```go
server, err := sage.NewNetworkServer(adapter, sage.ServerConfig{
    Addr:   ":8443",
    Origin: "https://my-agent.example", // 상대가 접속하는 주소
}, func(ctx context.Context, msg *types.Message) (*types.Message, error) {
    // msg.Security.AgentDID 가 메시지에 서명한 에이전트다.
    return reply, nil
})
err = server.StartTLS("cert.pem", "key.pem")
```

`examples/sage-enabled-agent` 에 두 프로세스가 메시지를 주고받는 예제가 있다.

## 설정

- **네트워크와 DID**: DID 에는 체인 이름만 들어간다. 네트워크는 `Network` 로 정한다. `did:sage:sepolia:...` 는 올바른 DID 가 아니다.
- **노드**: 레지스트리는 서로 다른 사업자가 운영하는 노드 둘 이상에서 읽고, 답이 모두 같아야 한다. 직접 운영하는 노드라면 `SingleTrustedNode` 를 켜고 하나만 쓸 수 있다. 그때는 그 노드가 에이전트와 키를 마음대로 정할 수 있다.
- **상대 주소**: 보통은 레지스트리에 적힌 주소로 보낸다. `SetRemoteEndpoint` 로 주소를 직접 정하면 사설 주소에도 접속하므로, 상대가 알려 준 주소를 그대로 넣으면 안 된다.
- **캐시**: `CacheTTL` 은 1분까지만 적용된다. 폐기한 키를 그보다 오래 믿지 않기 위해서다.

## 알아 둘 점

- **시작하고 1분 동안은 메시지를 거절한다.** 받은 메시지의 nonce 를 메모리에 두기 때문에, 재시작 전에 이미 받은 메시지인지 알 수 없어서다.
- **한 에이전트가 여러 프로세스로 돌면 `NewAdapterFor` 를 쓴다.** 프로세스들이 nonce 저장소를 함께 써야 같은 메시지를 두 번 받지 않는다. HSM 에 있는 키를 쓸 때도 이 함수를 쓴다.
- **서명은 내용을 숨기지 않는다.** 그래서 루프백이 아니면 TLS 가 필요하다.
- **거절한 이유는 로그에만 남는다.** 상대는 어떤 이유든 같은 답을 받는다.
- **스트리밍은 아직 없다.**

## 테스트

```bash
go test ./adapters/sage
```

블록체인 노드는 필요 없다. 테스트가 레지스트리 노드를 흉내 낸다.

## 라이선스

LGPL-3.0-or-later
