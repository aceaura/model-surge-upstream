// 静态服务器启动时可由环境变量生成本文件,写死应用服务器配置:
// window.MSP_CONFIG = { serverUrl: "http://后端地址", adminKey: "管理密钥" };
// serverUrl 非空=地址免填(留空表示同源);adminKey 非空=密钥免填;
// 两者均已知时跳过登录界面。默认空配置,全部手填。
window.MSP_CONFIG = window.MSP_CONFIG || {};
