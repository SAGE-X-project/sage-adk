# SAGE 어댑터

`sage-adk` 에이전트가 SAGE 0.9.0-draft.1.1 로 메시지를 주고받게 하는 패키지다. 보내는 메시지마다 서명하고, 검증을 모두 통과한 메시지만 핸들러에 넘긴다.

서명과 검증은 `sage` 의 `core/httpwire` 와 `core/wire` 가 맡는다. 이 패키지가 따로 정한 서명 형식은 없다. 예전 형식(`pkg/agent/core` 의 "Message" 서명, BLAKE3 로 서명하던 ADK 봉투, 4단계 핸드셰이크)은 받지 않는다.

## 구성

| 타입 | 하는 일 |
| --- | --- |
| `Adapter` | 에이전트 하나다. 자기 DID 와 서명 키, 믿는 레지스트리를 갖고 있다. |
| `Peer` | 상대 하나에게 메시지를 보낸다. 서명해 보내고, 상대가 서명한 답을 검증해 돌려준다. |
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
    CacheEnabled:    true,     // config.DefaultConfig 에서는 이미 켜져 있다
}
adapter, err := sage.NewAdapter(cfg, secret.From(passphrase))
```

보내는 쪽:

```go
peer, err := adapter.Peer("did:sage:ethereum:other-agent", sage.PeerOptions{})
reply, err := peer.Request(ctx, msg) // 답이 필요 없으면 SendMessage
```

`Peer` 는 만든 뒤에 바뀌지 않는다. 상대가 여럿이면 `Peer` 를 상대마다 하나씩 만들고, 여러 고루틴에서 같이 써도 된다. `protocol.ProtocolAdapter` 가 필요한 곳에는 `Peer` 를 넣는다. 받는 사람이 없는 `Adapter.SendMessage` 는 오류를 돌려준다.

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

`message.Router` 를 쓰는 프로그램은 어댑터를 라우터에 등록하고 `router.Route` 를 핸들러로 넘긴다. 라우터는 서명한 에이전트를 내세우는 메시지를 `Adapter.Verify` 로 확인한 뒤에만 핸들러에 넘긴다. `Verify` 는 이 서버가 방금 검증해서 넘긴 메시지만 통과시킨다.

`examples/sage-enabled-agent` 에 두 프로세스가 메시지를 주고받는 예제가 있다.

## 설정

- **네트워크와 DID**: DID 에는 체인 이름만 들어간다. 네트워크는 `Network` 로 정한다. `did:sage:sepolia:...` 는 올바른 DID 가 아니다.
- **노드**: 레지스트리는 서로 다른 사업자가 운영하는 노드 둘 이상에서 읽고, 답이 모두 같아야 한다. 직접 운영하는 노드라면 `SingleTrustedNode` 를 켜고 하나만 쓸 수 있다. 그때는 그 노드가 에이전트와 키를 마음대로 정할 수 있다.
- **상대 주소**: 보통은 레지스트리에 적힌 주소로 보낸다. `PeerOptions.Endpoint` 로 주소를 직접 정하면 사설 주소에도 접속하므로, 상대가 알려 준 주소를 그대로 넣으면 안 된다.
- **사설 인증서**: 상대의 TLS 인증서를 사설 기관이 발급했으면 `PeerOptions.RootCAs` 에 그 기관의 인증서를 넣는다.
- **캐시**: 레지스트리에서 읽은 기록은 `CacheTTL` 동안, 길어도 1분만 쓴다. 캐시는 끌 수 없어서 `CacheEnabled` 가 `false` 이면 어댑터를 만들지 못한다.
- **모르는 설정**: 설정 파일의 `sage` 절에 없는 이름이 있으면 읽기를 거절한다. 예전 버전의 `encryption_enabled` 같은 이름을 조용히 넘기면, 쓴 사람이 일어나지 않는 일을 믿게 되기 때문이다. 환경 변수 `SAGE_ENCRYPTION_ENABLED`, `SAGE_HANDSHAKE_ENABLED`, `SAGE_SIGNATURE_REQUIRED` 도 SAGE 를 켰는지와 상관없이 거절한다.

바꿀 수 있는 값과 기본값은 다음과 같다.

| 값 | 기본값 | 뜻 |
| --- | --- | --- |
| `SAGEConfig.MaxMessagesPerPeer` | 1000 | 상대 하나에게서 6분 동안 받는 메시지 수다. 넘으면 거절한다. |
| `ServerConfig.HandlerTimeout` | 2분 | 핸들러가 메시지 하나에 쓸 수 있는 시간이다. 하루까지 정할 수 있다. |
| `PeerOptions.Timeout` | 2분 30초 | 보내는 쪽이 답을 기다리는 시간이다. 상대 핸들러의 시간보다 길어야 한다. |
| `Limits.RequestsPerAddress` | 초당 20 (한꺼번에 40) | 주소 하나가 보낼 수 있는 요청 수다. |
| `Limits.LookupsPerSecond` | 초당 10 (한꺼번에 20) | 캐시에 없는 에이전트를 레지스트리에서 찾는 횟수다. 처음 보는 에이전트의 조회는 주소 하나가 이 값의 4분의 1까지만 쓴다. |
| `Limits.ConcurrentLookups` | 8 | 동시에 진행하는 조회 수다. 처음 보는 에이전트의 조회는 주소 하나가 절반까지만 쓴다. |

## 알아 둘 점

### 메시지를 받을 때

- **시작하고 1분 동안은 메시지를 거절한다.** 받은 메시지의 nonce 를 메모리에 두기 때문에, 재시작 전에 이미 받은 메시지인지 알 수 없어서다.
- **한 에이전트의 어댑터가 둘 이상이면 nonce 저장소를 함께 써야 한다.** 그러지 않으면 어댑터마다 같은 메시지를 한 번씩 받는다. 프로세스가 여럿이어도, 한 프로세스에 어댑터가 둘이어도 마찬가지다. `NewAdapterFor` 에 저장소를 넘긴다. HSM 에 있는 키를 쓸 때도 이 함수를 쓴다.
- **핸들러가 두 번 돌 수 있다.** 보내는 쪽이 답을 받지 못하면 메시지가 도착했는지 알 수 없다. 다시 보내면 새로 서명한 메시지이므로 핸들러가 한 번 더 돈다. 두 번 하면 안 되는 일이면 핸들러가 `AgentDID` 와 `MessageID` 를 기억해 두고 비교한다.
- **받은 메시지는 `Validate()` 를 통과하지 못한다.** `Security` 에 서명과 nonce 가 없기 때문이다. 둘 다 봉투에 있고 서버가 이미 확인했다. 서명처럼 보이는 값을 채워 넣으면 아무것도 증명하지 못하는 검사를 부르게 되므로 비워 둔다.
- **거절한 이유는 로그에만 남는다.** 상대는 어떤 이유든 같은 답을 받는다. 핸들러가 패닉하면 로그에 위치만 남기고 값은 남기지 않는다. 값에 메시지 내용이 들어 있을 수 있어서다.

### 폐기한 키를 얼마나 더 믿는가

키를 폐기해도 바로 막히지 않는다. 최종 확정된 블록만 읽기 때문에 이더리움에서는 보통 13분에서 20분이 지나야 폐기가 보이고, 캐시 때문에 1분까지 더 걸린다. 노드가 뒤처져 있으면 더 늦어질 수 있지만, 30분이 넘은 블록은 쓰지 않으므로 합쳐서 31분을 넘지 않는다. 그보다 빨리 막아야 하면 핸들러에서 그 에이전트를 직접 거절한다.

로컬 개발 체인은 최종 확정된 블록이 없어서 마지막 블록의 바로 앞 블록을 읽는다. 30분 규칙은 여기에도 적용된다. 새 블록이 나오지 않는 체인에서는 30분 뒤부터 모든 조회가 실패하므로, 블록을 주기적으로 만들게 해 둔다(예: `anvil --block-time 12`).

### 등록하지 않은 사람이 보내는 요청

서명을 확인하려면 먼저 보낸 에이전트를 레지스트리에서 찾아야 한다. 그래서 아무나 DID 를 지어내 조회를 일으킬 수 있다. 서버는 이것을 `Limits` 로 묶는다.

- **알던 상대의 조회는 따로 센다.** 검증된 메시지를 보낸 적이 있는 에이전트는 모르는 DID 가 쏟아져도 계속 보낼 수 있다. 레지스트리에서 사라졌거나 기록이 쓸 수 없게 된 에이전트는 더는 알던 상대로 치지 않는다. 노드가 답하지 않은 것은 에이전트 탓이 아니므로 그대로 둔다.
- **처음 보는 에이전트의 조회는 주소마다 몫이 있다.** 기본값이면 주소 하나가 초당 2번(한꺼번에 4번)까지 쓴다. 그래서 주소 하나가 지어낸 DID 를 계속 보내도 다른 주소에서 처음 연락하는 에이전트는 들어온다. 검증된 메시지가 오면 그 조회는 주소의 몫에서 빼므로, 여러 에이전트가 주소 하나를 함께 써도 된다.
- **IPv6 주소는 `/64` 마다 하나로 센다.**

`Limits` 가 막지 못하는 것도 있다.

- 주소가 많은 공격자는 처음 연락하는 에이전트를 그동안 막을 수 있다. 기본값이면 주소 다섯 개로 조회를 다 쓴다. IPv6 에서는 한 가입자가 `/64` 를 수백 개 넘게 받는 일이 흔해서 더 쉽다. 알던 상대는 영향을 받지 않는다. 서버를 다시 시작하면 모두 처음 보는 에이전트가 되므로, 공격을 받는 중에 재시작하면 알던 상대도 기다려야 한다.
- 레지스트리에 등록한 에이전트가 메시지를 많이 보내는 것은 `MaxMessagesPerPeer` 로만 막는다. 등록했다고 믿을 만한 에이전트인 것은 아니므로, 누구의 메시지를 받을지는 핸들러가 `AgentDID` 로 정한다.
- 연결이나 TLS 핸드셰이크를 쏟아붓는 공격은 막지 않는다. 앞에 둔 프록시나 방화벽이 할 일이다.
- 프록시 뒤에서는 모든 요청이 프록시의 주소로 온다. `PlaintextBehindProxy` 이면 주소별 제한과 주소별 몫이 모두 없어서, 한 사람이 처음 보는 에이전트의 조회를 다 쓸 수 있다. 프록시가 TLS 로 접속하면 `RequestsPerAddress` 를 음수로 두어야 하고, 그때도 마찬가지다. 그래서 프록시에서 주소별로 제한한다. 서버에서 나누려면 `ServerConfig.Middleware` 가 프록시가 알려 준 주소를 `r.RemoteAddr` 에 넣고 `RequestsPerAddress` 를 양수로 둔다. 보낸 사람이 직접 쓸 수 있는 헤더를 그대로 믿으면 안 된다.

다른 제한이 필요하면 `ServerConfig.Middleware` 를 쓴다. 본문을 읽거나 조회하기 전에 모든 요청이 이 함수를 먼저 지난다.

### 그 밖에

- **서명은 내용을 숨기지 않는다.** SAGE 는 이 버전에서 메시지를 암호화하지 않는다. 비밀은 TLS 가 지키므로, 루프백이 아니면 TLS 가 필요하다. TLS 를 끝내는 프록시는 내용을 읽을 수 있다.
- **크기에 한도가 있다.** HTTP 본문이 1 MiB 까지이고 메시지는 그 안에 base64 로 들어가므로, 메시지의 JSON 은 768 KiB 에 조금 못 미치는 크기까지 보낼 수 있다. `MessageID`, `ContextID`, `TaskID` 는 ASCII 로 128자까지다.
- **스트리밍은 아직 없다.**

## 테스트

```bash
go test ./adapters/sage
```

블록체인 노드는 필요 없다. 테스트가 레지스트리 노드를 흉내 낸다.

## 라이선스

LGPL-3.0-or-later
