let ws = null;
let currentUser = "";
let currentUserID = 0;
let token = localStorage.getItem("im_token") || "";
let heartbeatInterval = null;
let onlineRefreshInterval = null;
let myRooms = [];
let roomModalMode = "create";
let pendingRoomReply = null;
let currentTarget = "";
let joinStep = 1;

function formatTime(timestamp) {
    const date = new Date(timestamp * 1000);
    const now = new Date();
    const pad = n => String(n).padStart(2, "0");
    const hm = pad(date.getHours()) + ":" + pad(date.getMinutes());
    if (date.getFullYear() === now.getFullYear() &&
        date.getMonth() === now.getMonth() &&
        date.getDate() === now.getDate()) {
        return hm;
    }
    return (date.getMonth() + 1) + "月" + date.getDate() + "日 " + hm;
}

function appendChatMessage(from, content, time, room) {
    const div = document.getElementById("messages");
    if (!div) return;
    const bubble = document.createElement("div");
    const isMine = from === currentUser;
    bubble.className = "message-bubble " + (isMine ? "mine" : "other");
    const sender = document.createElement("div");
    sender.className = "sender";
    sender.textContent = (isMine ? "你" : from) + (room ? " @" + room : "");
    const contentDiv = document.createElement("div");
    contentDiv.className = "content";
    contentDiv.textContent = content;
    const timeDiv = document.createElement("div");
    timeDiv.className = "time";
    timeDiv.textContent = formatTime(time);
    bubble.appendChild(sender);
    bubble.appendChild(contentDiv);
    bubble.appendChild(timeDiv);
    div.appendChild(bubble);
    div.scrollTop = div.scrollHeight;
}

function appendSystemMsg(text) {
    const div = document.getElementById("messages");
    if (!div) return;
    const p = document.createElement("p");
    p.style.color = "#999";
    p.style.fontSize = "12px";
    p.style.textAlign = "center";
    p.textContent = text;
    div.appendChild(p);
    div.scrollTop = div.scrollHeight;
}

// ---- 登录/注册 ----
function switchToLogin() {
    document.getElementById("authTitle").textContent = "登录";
    document.getElementById("btnLogin").classList.remove("hidden");
    document.getElementById("btnToRegister").classList.remove("hidden");
    document.getElementById("btnDoRegister").classList.add("hidden");
    document.getElementById("btnBackToLogin").classList.add("hidden");
    document.getElementById("authMsg").textContent = "";
}

function switchToRegister() {
    document.getElementById("authTitle").textContent = "注册";
    document.getElementById("btnLogin").classList.add("hidden");
    document.getElementById("btnToRegister").classList.add("hidden");
    document.getElementById("btnDoRegister").classList.remove("hidden");
    document.getElementById("btnBackToLogin").classList.remove("hidden");
    document.getElementById("authMsg").textContent = "";
}

async function register() {
    const username = document.getElementById("authUsername").value.trim();
    const password = document.getElementById("authPassword").value.trim();
    if (!username || !password) return;
    const res = await fetch("/register", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ username, password })
    });
    const data = await res.json();
    if (res.ok) {
        document.getElementById("authMsg").textContent = "注册成功，请登录";
        switchToLogin();
    } else {
        document.getElementById("authMsg").textContent = data.error;
    }
}

async function login() {
    const username = document.getElementById("authUsername").value.trim();
    const password = document.getElementById("authPassword").value.trim();
    if (!username || !password) return;
    const res = await fetch("/login", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ username, password })
    });
    const data = await res.json();
    if (res.ok && data.token) {
        localStorage.setItem("im_token", data.token);
        token = data.token;
        currentUser = username;
        try {
            const payload = JSON.parse(atob(data.token.split('.')[1]));
            currentUserID = payload.user_id;
        } catch (e) {}
        window.location.href = "/";
    } else {
        document.getElementById("authMsg").textContent = data.error || "登录失败";
    }
}

// ---- WebSocket ----
function connectWebSocket() {
    if (!token) return;
    ws = new WebSocket("ws://localhost:8080/ws?token=" + token);
    ws.onopen = function() {
        appendSystemMsg("已连接到服务器");
        heartbeatInterval = setInterval(() => {
            if (ws && ws.readyState === WebSocket.OPEN) {
                ws.send(JSON.stringify({ type: "ping" }));
            }
        }, 20000);
        updateOnlineUsers();
        onlineRefreshInterval = setInterval(updateOnlineUsers, 10000);
        // 拉取所有房间列表
        ws.send(JSON.stringify({ to: "server", content: "/roomsall" }));
    };
    ws.onmessage = function(event) {
        try {
            const msg = JSON.parse(event.data);
            if (msg.type === "pong") return;
            // 所有房间列表（含私密房间）
            if (msg.type === "rooms_all") {
                renderRoomList(msg.rooms);
                return;
            }
            // 我加入的房间列表（兼容旧命令）
            if (msg.type === "rooms") {
                renderRoomList(msg.rooms);
                return;
            }
            // 在线用户列表
            if (Array.isArray(msg)) {
                renderOnlineUsers(msg);
                return;
            }
            // 聊天消息
            if (msg.from && msg.content) {
                const isRoomMsg = msg.to && msg.to.startsWith("#");
                appendChatMessage(msg.from, msg.content, msg.time || Math.floor(Date.now()/1000), isRoomMsg ? msg.to : null);
                return;
            }
            // 系统消息
            appendSystemMsg(event.data);
        } catch (e) {
            const text = event.data;
            if (pendingRoomReply && text && !text.startsWith("系统:")) {
                const cb = pendingRoomReply;
                pendingRoomReply = null;
                cb(text);
            }
            appendSystemMsg(text);
        }
    };
    ws.onclose = function() {
        appendSystemMsg("连接已关闭");
        ws = null;
        clearInterval(heartbeatInterval);
        clearInterval(onlineRefreshInterval);
    };
    ws.onerror = function() {
        appendSystemMsg("连接错误");
    };
}

function updateOnlineUsers() {
    if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ to: "server", content: "/online" }));
    }
}

function renderOnlineUsers(users) {
    const ul = document.getElementById("onlineUsers");
    if (!ul) return;
    ul.innerHTML = users.map(u => `<li onclick="setTarget('${u}')">${u}</li>`).join("");
    const countEl = document.getElementById("onlineCount");
    if (countEl) countEl.textContent = users.length + " 人在线";
}

function renderRoomList(rooms) {
    myRooms = rooms;
    const ul = document.getElementById("roomList");
    if (!ul) return;
    ul.innerHTML = rooms.map(r => `<li onclick="onRoomClick(this)" data-name="${r.name}" data-private="${r.is_private}" data-joined="${!!r.joined}">${r.is_private ? "🔒 " : ""}# ${r.name}</li>`).join("");
}

function refreshRoomList() {
    if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ to: "server", content: "/roomsall" }));
    }
}

function onRoomClick(el) {
    const name = el.dataset.name;
    const isPrivate = el.dataset.private === "true";
    const joined = el.dataset.joined === "true";
    if (joined) {
        setTarget("#" + name);
        return;
    }
    if (isPrivate) {
        // 私密房间：弹窗输入密码
        openJoinRoomModal(name);
        return;
    }
    // 公开房间：直接加入并进入
    if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ to: "server", content: "/join " + name }));
        setTarget("#" + name);
        refreshRoomList();
    } else {
        appendSystemMsg("连接已断开");
    }
}

// ---- 群聊功能（弹窗创建/加入） ----
function openCreateRoomModal() {
    roomModalMode = "create";
    document.getElementById("roomModalTitle").textContent = "创建房间";
    document.getElementById("roomModalOk").textContent = "创建";
    document.getElementById("createPassOptions").style.display = "block";
    document.getElementById("modalPassRow").style.display = "none";
    document.querySelector('input[name="roomPassOpt"][value="public"]').checked = true;
    document.getElementById("modalRoomName").value = "";
    document.getElementById("modalRoomPass").value = "";
    setRoomModalMsg("");
    document.getElementById("roomModal").style.display = "flex";
    document.getElementById("modalRoomName").focus();
}

function openJoinRoomModal(name) {
    roomModalMode = "join";
    joinStep = 1;
    document.getElementById("roomModalTitle").textContent = "加入房间";
    document.getElementById("roomModalOk").textContent = "加入";
    document.getElementById("createPassOptions").style.display = "none";
    document.getElementById("modalPassRow").style.display = "none";
    document.getElementById("modalRoomName").value = name ? name.replace(/^#/, "") : "";
    document.getElementById("modalRoomPass").value = "";
    setRoomModalMsg("");
    document.getElementById("roomModal").style.display = "flex";
    if (name) {
        // 点击私密房间进入：直接进入密码步骤
        joinStep = 2;
        document.getElementById("modalPassRow").style.display = "flex";
        document.getElementById("modalRoomPass").placeholder = "输入房间密码";
        document.getElementById("modalRoomPass").focus();
    } else {
        document.getElementById("modalRoomName").focus();
    }
}

function closeRoomModal() {
    document.getElementById("roomModal").style.display = "none";
    pendingRoomReply = null;
}

function setRoomModalMsg(text) {
    document.getElementById("roomModalMsg").textContent = text;
}

function toggleModalPass() {
    const opt = document.querySelector('input[name="roomPassOpt"]:checked');
    document.getElementById("modalPassRow").style.display =
        (opt && opt.value === "private") ? "flex" : "none";
}

function submitRoomModal() {
    const name = document.getElementById("modalRoomName").value.trim();
    if (!name) return setRoomModalMsg("请输入房间名");
    if (!ws || ws.readyState !== WebSocket.OPEN) return setRoomModalMsg("连接已断开");
    if (roomModalMode === "create") {
        let pass = document.getElementById("modalRoomPass").value.trim();
        const opt = document.querySelector('input[name="roomPassOpt"]:checked');
        if (opt && opt.value === "private") {
            if (!pass) return setRoomModalMsg("请设置房间密码");
        } else {
            pass = "";
        }
        const content = "/create " + name + (pass ? "|" + pass : "");
        setRoomModalMsg("请稍候...");
        pendingRoomReply = function(reply) {
            if (reply === null) {
                closeRoomModal();
                return;
            }
            if (reply && reply.indexOf("成功") >= 0) {
                closeRoomModal();
                setTarget("#" + name);
                refreshRoomList();
                return;
            }
            setRoomModalMsg(reply || "操作失败");
        };
        ws.send(JSON.stringify({ to: "server", content: content }));
        return;
    }
    // 加入房间：两步流程（先房间名，私密房间再输密码）
    if (joinStep === 1) {
        setRoomModalMsg("请稍候...");
        pendingRoomReply = function(reply) {
            if (reply === null) {
                closeRoomModal();
                return;
            }
            if (reply && reply.indexOf("需要密码") >= 0) {
                joinStep = 2;
                document.getElementById("modalPassRow").style.display = "flex";
                document.getElementById("modalRoomPass").placeholder = "输入房间密码";
                setRoomModalMsg("该房间需要密码，请输入后重试");
                document.getElementById("modalRoomPass").focus();
                return;
            }
            if (reply && reply.indexOf("已加入") >= 0) {
                closeRoomModal();
                setTarget("#" + name);
                refreshRoomList();
                return;
            }
            setRoomModalMsg(reply || "操作失败");
        };
        ws.send(JSON.stringify({ to: "server", content: "/join " + name }));
        return;
    }
    const pass = document.getElementById("modalRoomPass").value.trim();
    if (!pass) return setRoomModalMsg("请输入房间密码");
    setRoomModalMsg("请稍候...");
    pendingRoomReply = function(reply) {
        if (reply === null) {
            closeRoomModal();
            return;
        }
        if (reply && reply.indexOf("已加入") >= 0) {
            closeRoomModal();
            setTarget("#" + name);
            refreshRoomList();
            return;
        }
        setRoomModalMsg(reply || "操作失败");
    };
    ws.send(JSON.stringify({ to: "server", content: "/join " + name + "|" + pass }));
}

function setTarget(target) {
    if (target === currentTarget) return;
    currentTarget = target;
    // 切换会话时清空上一个会话的消息
    document.getElementById("messages").innerHTML = "";
    const header = document.getElementById("chatTarget");
    const btn = document.getElementById("btnExitChat");
    if (target.startsWith("#")) {
        header.textContent = "群聊: " + target;
    } else {
        header.textContent = "私聊: " + target;
    }
    if (btn) btn.style.display = "inline-block";
}

function exitChat() {
    const target = currentTarget;
    if (target.startsWith("#")) {
        const roomName = target.slice(1);
        if (ws && ws.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify({ to: "server", content: "/leave " + roomName }));
        }
        appendSystemMsg("已退出房间: " + roomName);
        refreshRoomList();
    } else if (target) {
        appendSystemMsg("已退出私聊");
    }
    currentTarget = "";
    document.getElementById("messages").innerHTML = "";
    document.getElementById("chatTarget").textContent = "私聊";
    const btn = document.getElementById("btnExitChat");
    if (btn) btn.style.display = "none";
}

function disconnect() {
    if (ws) {
        ws.close();
        ws = null;
    }
    clearInterval(heartbeatInterval);
    clearInterval(onlineRefreshInterval);
    localStorage.removeItem("im_token");
    window.location.href = "/login.html";
}

function sendMsg() {
    const content = document.getElementById("msgInput").value.trim();
    const target = currentTarget;
    if (!content || !ws) return;
    if (!target) {
        appendSystemMsg("请先点击左侧用户或房间开始聊天");
        return;
    }
    if (target === currentUser) {
        appendSystemMsg("不能给自己发消息");
        document.getElementById("msgInput").value = "";
        return;
    }
    const now = Math.floor(Date.now() / 1000);
    ws.send(JSON.stringify({ to: target, content: content, time: now }));
    appendChatMessage(currentUser, content, now);
    document.getElementById("msgInput").value = "";
}

async function loadHistory() {
    const peer = currentTarget;
    if (!peer) return alert("请先点击左侧用户或房间，再查看历史");
    const isRoom = peer.startsWith("#");
    let url;
    if (isRoom) {
        url = "/room/messages?token=" + token + "&room_name=" + encodeURIComponent(peer.slice(1)) + "&page=1&size=30";
    } else {
        url = "/messages?token=" + token + "&peer_name=" + encodeURIComponent(peer) + "&page=1&size=30";
    }
    const res = await fetch(url);
    const data = await res.json();
    if (!res.ok) return alert(data.error || "加载历史失败");
    document.getElementById("messages").innerHTML = "";
    const messages = (data.messages || []).reverse();
    if (messages.length === 0) {
        appendSystemMsg("暂无聊天记录");
        return;
    }
    messages.forEach(msg => {
        const sender = isRoom ? msg.from : (msg.from_id === currentUserID ? currentUser : peer);
        appendChatMessage(sender, msg.content, msg.created_at_unix || new Date(msg.created_at).getTime()/1000, isRoom ? peer : null);
    });
}

// 页面初始化
window.onload = function() {
    if (document.getElementById("authArea")) {
        switchToLogin();
    }
    if (document.getElementById("messages")) {
        if (!token) {
            window.location.href = "/login.html";
            return;
        }
        try {
            const payload = JSON.parse(atob(token.split('.')[1]));
            currentUser = payload.user_name;
            currentUserID = payload.user_id;
        } catch (e) {
            currentUser = "unknown";
        }
        document.getElementById("currentUserDisplay").textContent = currentUser;
        connectWebSocket();
    }
};
