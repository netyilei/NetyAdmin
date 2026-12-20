// 请求响应参数（V2 信封：code / message_key / data；成功码 10000）
export interface ResultData<T = unknown> {
  code: string;
  message_key?: string;
  data: T;
}

// V2 分页结构（固定字段 snake_case）
export interface Page<T> {
  list: T[];
  total: number;
  page: number;
  page_size: number;
}

// 登录模块
export namespace Login {
  export interface ReqLoginForm {
    username: string;
    password: string;
    captchaId: string;
    captchaCode: string;
  }
  export interface ResLogin {
    access_token: string;
    refresh_token: string;
    expires_in: number;
    must_change_password: boolean;
    profile: { id: string; username: string; name: string; email?: string };
  }
  export interface ResAuthButtons {
    acts: string[];
  }
}
